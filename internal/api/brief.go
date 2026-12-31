package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/sroberts/shelf/internal/brief"
	"github.com/sroberts/shelf/internal/config"
	"github.com/sroberts/shelf/internal/kosync"
)

// BriefService reads and changes the morning brief's settings, builds briefs,
// and runs the daily schedule. The CLI, the TUI, REST and MCP all use it.
//
// config.toml is the only copy of the settings. Every call reads it afresh,
// so a change made in the TUI, or by hand, reaches a running `shelf serve`
// without a restart.
type BriefService struct {
	ConfigFile  string
	Paths       config.Paths
	LibraryRoot string
	// Chat writes the overview; nil leaves it out.
	Chat brief.Chat
	Log  *slog.Logger
	Now  func() time.Time

	svc *Service
	ctx context.Context
	wg  sync.WaitGroup
	// wake makes Run look at the settings at once after a change here.
	wake chan struct{}

	// buildMu runs one build at a time. A second finds the first one's book.
	buildMu sync.Mutex

	mu      sync.Mutex
	pending int
	last    *BriefBuild
}

const (
	// briefPoll is how often Run rereads the settings, and so how late a
	// change made outside this process, or a brief, can be.
	briefPoll = 30 * time.Second
	// briefWait is how long a request waits for a build before it answers
	// that one is still going. The overview can take an LLM minutes, and
	// `shelf serve` ends a response after one.
	briefWait = 40 * time.Second
	// maxPendingBriefs bounds the builds waiting their turn.
	maxPendingBriefs = 4

	maxBriefTitle    = 100 // characters
	maxBriefLookback = 31 * 24 * time.Hour
)

// NewBriefService builds briefs under ctx, which should end when the caller
// stops. svc supplies the index and the delivery queue.
func NewBriefService(ctx context.Context, svc *Service, cfg *config.Config, configFile string) *BriefService {
	return &BriefService{
		ConfigFile: configFile, Paths: cfg.Paths, LibraryRoot: cfg.LibraryRoot,
		svc: svc, ctx: ctx, wake: make(chan struct{}, 1),
	}
}

// Wait blocks until every build has stopped. Cancel the context first.
func (bs *BriefService) Wait() { bs.wg.Wait() }

// BriefStatus is the morning brief's settings and what they lead to.
type BriefStatus struct {
	// Enabled is whether `shelf serve` builds one each day: whether Time is set.
	Enabled bool `json:"enabled"`
	// Time is the local time of day it is built, as HH:MM; empty when off.
	Time string `json:"time"`
	// Timezone is an IANA name; empty means the server's own.
	Timezone string `json:"timezone"`
	// Account is the reader account set; empty means the default one.
	Account  string `json:"account"`
	Title    string `json:"title"`
	Lookback string `json:"lookback"`

	// DeliversTo is the account a brief built now would go to.
	DeliversTo string `json:"delivers_to,omitempty"`
	// Problem says why a brief can't be built as things stand.
	Problem string `json:"problem,omitempty"`
	// NextRun is when the next one is due, if it is on.
	NextRun  int64       `json:"next_run_unix,omitempty"`
	Building bool        `json:"building"`
	Last     *BriefBuild `json:"last,omitempty"`
}

// BriefPatch changes the settings it names and leaves the rest.
type BriefPatch struct {
	Time     *string `json:"time"`
	Timezone *string `json:"timezone"`
	Account  *string `json:"account"`
	Title    *string `json:"title"`
	Lookback *string `json:"lookback"`
}

// BriefOptions are for one build.
type BriefOptions struct {
	NoDeliver bool `json:"no_deliver"`
	NoAI      bool `json:"no_ai"`
	// Account overrides the configured one for this build; CLI only.
	Account string `json:"-"`
}

// BriefBuild is what one build did.
type BriefBuild struct {
	// Building is true when the build is still going; nothing else is set.
	Building bool   `json:"building,omitempty"`
	Day      string `json:"day,omitempty"`
	// Items is how many issues it gathered. Zero with no Path means there
	// was no mail, so no brief was built.
	Items   int    `json:"items"`
	Path    string `json:"path,omitempty"`
	BookID  int64  `json:"book_id,omitempty"`
	Existed bool   `json:"existed"`
	Queued  bool   `json:"queued"`
	Account string `json:"account,omitempty"`
	// Finished and Error are for a build looked back on.
	Finished int64  `json:"finished_unix,omitempty"`
	Error    string `json:"error,omitempty"`
}

func (bs *BriefService) load() (config.Brief, error) {
	cfg, err := config.LoadFile(bs.ConfigFile, bs.Paths)
	return cfg.Brief, err
}

// Status reads the settings.
func (bs *BriefService) Status() (*BriefStatus, error) {
	b, err := bs.load()
	if err != nil {
		return nil, err
	}
	return bs.describe(b), nil
}

func (bs *BriefService) describe(b config.Brief) *BriefStatus {
	st := &BriefStatus{
		Time: b.Time, Timezone: b.Timezone, Account: b.Account, Title: b.Title,
		Lookback: b.Lookback.Short(),
	}
	if hour, minute, loc, on, err := b.BriefClock(); err != nil {
		st.Problem = err.Error()
	} else if on {
		st.Enabled = true
		st.NextRun = brief.NextRun(bs.now(), hour, minute, loc).Unix()
	}
	if who, err := bs.account(b.Account); err != nil {
		st.Problem = strings.TrimPrefix(err.Error(), ErrBadRequest.Error()+": ")
	} else {
		st.DeliversTo = who
	}
	bs.mu.Lock()
	defer bs.mu.Unlock()
	st.Building = bs.pending > 0
	if bs.last != nil {
		last := *bs.last
		st.Last = &last
	}
	return st
}

// account is the reader account a brief goes to, checked to exist: a brief
// queued for nobody would be found out only by its absence.
func (bs *BriefService) account(name string) (string, error) {
	if bs.svc.Deliveries == nil {
		return "", badRequest("there are no reader accounts; create one for the reader first")
	}
	who, err := bs.svc.DeliveryAccount(name)
	if err != nil {
		return "", err
	}
	users, err := bs.svc.Deliveries.UserList()
	if err != nil {
		return "", err
	}
	for _, u := range users {
		if u.Username == who {
			return who, nil
		}
	}
	return "", badRequest("there is no reader account named %q", who)
}

// Update changes the settings and saves them to config.toml.
func (bs *BriefService) Update(p BriefPatch) (*BriefStatus, error) {
	if p == (BriefPatch{}) {
		return nil, badRequest("nothing to change: give time, timezone, account, title or lookback")
	}
	b, err := bs.load()
	if err != nil {
		return nil, err
	}
	if p.Time != nil {
		b.Time = strings.TrimSpace(*p.Time)
		if b.Time != "" {
			t, err := time.Parse("15:04", b.Time)
			if err != nil {
				return nil, badRequest("the time %q is not a 24-hour time such as 05:30; leave it empty to turn the brief off", b.Time)
			}
			b.Time = t.Format("15:04")
		}
	}
	if p.Timezone != nil {
		b.Timezone = strings.TrimSpace(*p.Timezone)
		// "Local" is Go's name for the server's zone, not an IANA one.
		if _, err := time.LoadLocation(b.Timezone); err != nil || b.Timezone == "Local" {
			return nil, badRequest("%q is not a time zone name such as America/New_York", b.Timezone)
		}
	}
	if p.Account != nil {
		b.Account = kosync.NormalizeUsername(*p.Account)
		if b.Account != "" {
			if _, err := bs.account(b.Account); err != nil {
				return nil, err
			}
		}
	}
	if p.Title != nil {
		b.Title = strings.TrimSpace(*p.Title)
		if b.Title == "" {
			b.Title = config.Default().Brief.Title
		}
		if utf8.RuneCountInString(b.Title) > maxBriefTitle || strings.ContainsFunc(b.Title, unicode.IsControl) {
			return nil, badRequest("the title must be one line of at most %d characters", maxBriefTitle)
		}
	}
	if p.Lookback != nil {
		d, err := time.ParseDuration(strings.TrimSpace(*p.Lookback))
		if err != nil || d < time.Hour || d > maxBriefLookback {
			return nil, badRequest("the lookback %q is not a duration from 1h to %s", *p.Lookback, config.Duration{Duration: maxBriefLookback}.Short())
		}
		b.Lookback = config.Duration{Duration: d}
	}

	cfg, err := config.SetBrief(bs.ConfigFile, bs.Paths, b)
	if err != nil {
		return nil, err
	}
	select {
	case bs.wake <- struct{}{}:
	default:
	}
	return bs.describe(cfg.Brief), nil
}

// Build makes today's brief and waits for it.
func (bs *BriefService) Build(ctx context.Context, opts BriefOptions) (*BriefBuild, error) {
	return bs.build(ctx, opts, 0)
}

// StartBuild makes today's brief for a client that can't wait for as long as
// an LLM may take: past briefWait it answers with Building set, the build
// carries on, and Status reports how it went.
func (bs *BriefService) StartBuild(ctx context.Context, opts BriefOptions) (*BriefBuild, error) {
	bs.mu.Lock()
	full := bs.pending >= maxPendingBriefs
	bs.mu.Unlock()
	if full {
		return nil, fmt.Errorf("%w: a brief is already being built", ErrConflict)
	}
	return bs.build(ctx, opts, briefWait)
}

func (bs *BriefService) build(ctx context.Context, opts BriefOptions, wait time.Duration) (*BriefBuild, error) {
	bs.mu.Lock()
	bs.pending++
	bs.mu.Unlock()

	type outcome struct {
		res *BriefBuild
		err error
	}
	done := make(chan outcome, 1)
	bs.wg.Go(func() {
		bs.buildMu.Lock()
		res, err := bs.run(opts)
		bs.buildMu.Unlock()

		last := BriefBuild{}
		if res != nil {
			last = *res
		}
		if err != nil {
			last.Error = briefFailure(err)
		}
		last.Finished = bs.now().Unix()
		bs.mu.Lock()
		bs.pending--
		bs.last = &last
		bs.mu.Unlock()
		bs.report(res, err)
		done <- outcome{res, err}
	})

	var timeout <-chan time.Time
	if wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		timeout = timer.C
	}
	select {
	case o := <-done:
		return o.res, o.err
	case <-timeout:
		return &BriefBuild{Building: true}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// briefFailure is a failed build in words a client may see. As for a failed
// request, anything but the caller's own mistake is left to the log.
func briefFailure(err error) string {
	if errors.Is(err, ErrBadRequest) {
		return strings.TrimPrefix(err.Error(), ErrBadRequest.Error()+": ")
	}
	return "the brief could not be built; shelf's log says why"
}

func (bs *BriefService) report(res *BriefBuild, err error) {
	log := bs.logger()
	switch {
	case err != nil:
		log.Error("morning brief failed", "err", err)
	case res.Path == "":
		log.Info("no mail for the morning brief", "day", res.Day)
	case !res.Existed:
		log.Info("morning brief built", "day", res.Day, "issues", res.Items, "path", res.Path, "queued", res.Queued)
	}
}

func (bs *BriefService) run(opts BriefOptions) (*BriefBuild, error) {
	cfg, err := bs.load()
	if err != nil {
		return nil, err
	}
	loc := time.Local
	if cfg.Timezone != "" {
		if loc, err = time.LoadLocation(cfg.Timezone); err != nil {
			return nil, fmt.Errorf("brief timezone: %w", err)
		}
	}
	b := &brief.Builder{
		DB:          bs.svc.DB,
		LibraryRoot: bs.LibraryRoot,
		StageDir:    filepath.Join(bs.Paths.Cache, "brief"),
		Title:       cfg.Title,
		Lookback:    cfg.Lookback.Duration,
		Location:    loc,
		Log:         bs.Log,
		Now:         bs.Now,
	}
	if !opts.NoAI {
		b.Chat = bs.Chat
	}
	if !opts.NoDeliver {
		if opts.Account != "" {
			cfg.Account = opts.Account
		}
		if b.Account, err = bs.account(cfg.Account); err != nil {
			return nil, err
		}
		b.Deliveries = bs.svc.Deliveries
	}
	res, err := b.Build(bs.ctx)
	if err != nil {
		return nil, err
	}
	out := &BriefBuild{Day: res.Day, Items: res.Items, Existed: res.Existed, Queued: res.Queued, Account: b.Account}
	if res.Book != nil {
		out.Path, out.BookID = res.Book.Path, res.Book.ID
	}
	return out, nil
}

// Run builds a brief each day at the configured time until ctx ends.
func (bs *BriefService) Run(ctx context.Context) {
	var (
		sched    brief.Schedule
		current  config.Brief
		loadErr  string
		reported string
	)
	tick := time.NewTicker(briefPoll)
	defer tick.Stop()
	for {
		// A file caught half-edited keeps the settings it last had.
		if b, err := bs.load(); err == nil {
			current, loadErr = b, ""
		} else if err.Error() != loadErr {
			loadErr = err.Error()
			bs.logger().Error("morning brief settings not read; keeping the last ones", "err", err)
		}
		hour, minute, loc, on, _ := current.BriefClock()
		if now := fmt.Sprint(current); now != reported {
			reported = now
			if on {
				bs.logger().Info("morning brief scheduled", "time", current.Time, "zone", loc.String())
			}
		}
		if sched.Due(bs.now(), hour, minute, loc, on) {
			_, _ = bs.Build(ctx, BriefOptions{}) // reported by the build itself
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-bs.wake:
		}
	}
}

func (bs *BriefService) now() time.Time {
	if bs.Now != nil {
		return bs.Now()
	}
	return time.Now()
}

func (bs *BriefService) logger() *slog.Logger {
	if bs.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return bs.Log
}

func (s *Server) briefService(w http.ResponseWriter) (*BriefService, bool) {
	if s.svc.Brief == nil {
		writeError(w, http.StatusServiceUnavailable, "the morning brief is not available")
		return nil, false
	}
	return s.svc.Brief, true
}

func (s *Server) getBrief(w http.ResponseWriter, r *http.Request, _ string) {
	if bs, ok := s.briefService(w); ok {
		res, err := bs.Status()
		s.respond(w, r, res, err)
	}
}

func (s *Server) patchBrief(w http.ResponseWriter, r *http.Request, _ string) {
	bs, ok := s.briefService(w)
	if !ok {
		return
	}
	var p BriefPatch
	if !s.decodeBody(w, r, &p, `body must be like {"time": "05:30", "account": "x4"}`) {
		return
	}
	res, err := bs.Update(p)
	s.respond(w, r, res, err)
}

func (s *Server) buildBrief(w http.ResponseWriter, r *http.Request, _ string) {
	bs, ok := s.briefService(w)
	if !ok {
		return
	}
	var opts BriefOptions
	if !s.decodeBody(w, r, &opts, `body must be {} or {"no_deliver": true, "no_ai": true}`) {
		return
	}
	res, err := bs.StartBuild(r.Context(), opts)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	status := http.StatusOK
	if res.Building {
		status = http.StatusAccepted
	}
	writeJSON(w, status, res)
}
