package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"time"

	"github.com/sroberts/shelf/internal/ai"
	"github.com/sroberts/shelf/internal/api"
	"github.com/sroberts/shelf/internal/config"
)

var cmdBrief = &command{
	name:    "brief",
	summary: "build today's morning brief and queue it for the reader, or change its settings",
	usage: "brief [--account NAME] [--no-deliver] [--no-ai] [--json]\n" +
		"  shelf brief config [--time HH:MM|off] [--timezone ZONE] [--account NAME] [--title T] [--lookback 24h] [--json]",
	run: func(ctx context.Context, a *app, args []string) error {
		if len(args) > 0 && args[0] == "config" {
			return runBriefConfig(ctx, a, args[1:])
		}
		fs := newFlagSet("brief")
		account := fs.String("account", "", "reader account to queue it for (default [brief] account, [kosync] user, or the only one)")
		noDeliver := fs.Bool("no-deliver", false, "build it, but do not queue it")
		noAI := fs.Bool("no-ai", false, "leave out the overview even if an LLM is configured")
		asJSON := fs.Bool("json", false, "emit the result as JSON")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return fmt.Errorf("%w: brief takes no arguments but config", errUsage)
		}

		bs, done, err := openBriefService(ctx, a, !*noDeliver)
		if err != nil {
			return err
		}
		defer done()
		res, err := bs.Build(ctx, api.BriefOptions{Account: *account, NoDeliver: *noDeliver, NoAI: *noAI})
		if err != nil {
			return err
		}
		if *asJSON {
			return emitJSON(res)
		}
		printBriefResult(res)
		return nil
	},
}

// runBriefConfig shows the settings, or changes those whose flags are given.
func runBriefConfig(ctx context.Context, a *app, args []string) error {
	fs := newFlagSet("brief config")
	at := fs.String("time", "", `local time to build it each day, as HH:MM, or "off"`)
	timezone := fs.String("timezone", "", `IANA time zone such as America/New_York ("" for this machine's)`)
	account := fs.String("account", "", `reader account it goes to ("" for the default one)`)
	title := fs.String("title", "", "title; the date is appended")
	lookback := fs.String("lookback", "", "how far back it gathers mail, such as 24h")
	asJSON := fs.Bool("json", false, "emit the settings as JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("%w: brief config takes no arguments", errUsage)
	}
	if *at == "off" {
		*at = ""
	}
	var patch api.BriefPatch
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "time":
			patch.Time = at
		case "timezone":
			patch.Timezone = timezone
		case "account":
			patch.Account = account
		case "title":
			patch.Title = title
		case "lookback":
			patch.Lookback = lookback
		}
	})

	bs, done, err := openBriefService(ctx, a, true)
	if err != nil {
		return err
	}
	defer done()
	var st *api.BriefStatus
	if patch == (api.BriefPatch{}) {
		st, err = bs.Status()
	} else {
		st, err = bs.Update(patch)
	}
	if err != nil {
		return err
	}
	if *asJSON {
		return emitJSON(st)
	}
	printBriefStatus(st)
	return nil
}

func printBriefStatus(st *api.BriefStatus) {
	or := func(s, empty string) string {
		if s == "" {
			return empty
		}
		return s
	}
	fmt.Printf("time      %s\n", or(st.Time, "off"))
	fmt.Printf("timezone  %s\n", or(st.Timezone, "this machine's"))
	fmt.Printf("account   %s\n", or(st.Account, "default"))
	fmt.Printf("title     %s\n", st.Title)
	fmt.Printf("lookback  %s\n", st.Lookback)
	if st.NextRun != 0 {
		fmt.Printf("\nnext: %s, while `shelf serve` is running\n", time.Unix(st.NextRun, 0).Format("Mon 2 Jan 15:04 MST"))
	}
	if st.Problem != "" {
		fmt.Printf("\nproblem: %s\n", st.Problem)
	}
}

func printBriefResult(res *api.BriefBuild) {
	switch {
	case res.Path == "":
		fmt.Printf("no new mail to brief; no brief for %s\n", res.Day)
		return
	case res.Existed:
		fmt.Printf("the brief for %s is already in the library: %s\n", res.Day, res.Path)
	default:
		fmt.Printf("built the brief for %s from %d issue(s): %s\n", res.Day, res.Items, res.Path)
	}
	if res.Queued {
		fmt.Printf("queued for %s\n", res.Account)
	}
}

// openBriefService sets the brief up for a one-off command. withAccounts
// opens the reader accounts and their queue, which a build that queues
// nothing has no use for.
func openBriefService(ctx context.Context, a *app, withAccounts bool) (*api.BriefService, func(), error) {
	cfg, err := a.config()
	if err != nil {
		return nil, nil, err
	}
	db, err := a.index()
	if err != nil {
		return nil, nil, err
	}
	svc := &api.Service{DB: db, DefaultUser: cfg.Kosync.User}
	done := func() {}
	if withAccounts {
		store, err := a.progressStore()
		if err != nil {
			return nil, nil, err
		}
		svc.Deliveries = store
		done = func() { store.Close() }
	}
	bs := newBriefService(ctx, svc, cfg, ai.FromEnv(), nil)
	return bs, func() { bs.Wait(); done() }, nil
}

// newBriefService is the brief as every frontend here uses it. A nil client
// leaves out the overview.
func newBriefService(ctx context.Context, svc *api.Service, cfg *config.Config, client *ai.Client, logger *slog.Logger) *api.BriefService {
	bs := api.NewBriefService(ctx, svc, cfg, cfg.File)
	bs.Log = logger
	if client != nil {
		bs.Chat = func(ctx context.Context, system, user string, maxTokens int) (string, error) {
			text, _, err := client.Chat(ctx, system, user, maxTokens)
			return text, err
		}
	}
	return bs
}
