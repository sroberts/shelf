package main

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/sroberts/shelf/internal/ai"
	"github.com/sroberts/shelf/internal/api"
	"github.com/sroberts/shelf/internal/brief"
	"github.com/sroberts/shelf/internal/config"
	"github.com/sroberts/shelf/internal/kosync"
	"github.com/sroberts/shelf/internal/library"
)

var cmdBrief = &command{
	name:    "brief",
	summary: "build today's morning brief from the last day's mail and queue it for the reader",
	usage:   "brief [--account NAME] [--no-deliver] [--no-ai] [--json]",
	run: func(ctx context.Context, a *app, args []string) error {
		fs := newFlagSet("brief")
		account := fs.String("account", "", "reader account to queue it for (default [brief] account, [kosync] user, or the only one)")
		noDeliver := fs.Bool("no-deliver", false, "build it, but do not queue it")
		noAI := fs.Bool("no-ai", false, "leave out the overview even if an LLM is configured")
		asJSON := fs.Bool("json", false, "emit the result as JSON")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return fmt.Errorf("%w: brief takes no arguments", errUsage)
		}

		cfg, err := a.config()
		if err != nil {
			return err
		}
		db, err := a.index()
		if err != nil {
			return err
		}
		var store *kosync.Store
		if !*noDeliver {
			if store, err = a.progressStore(); err != nil {
				return err
			}
			defer store.Close()
		}
		var client *ai.Client
		if !*noAI {
			client = ai.FromEnv()
		}
		if *account != "" {
			cfg.Brief.Account = *account
		}

		b, err := briefBuilder(cfg, db, store, client, nil)
		if err != nil {
			return err
		}
		res, err := b.Build(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			out := struct {
				Day     string `json:"day"`
				Items   int    `json:"items"`
				Path    string `json:"path,omitempty"`
				Existed bool   `json:"existed"`
				Queued  bool   `json:"queued"`
				Account string `json:"account,omitempty"`
			}{Day: res.Day, Items: res.Items, Existed: res.Existed, Queued: res.Queued, Account: b.Account}
			if res.Book != nil {
				out.Path = res.Book.Path
			}
			return emitJSON(out)
		}
		printBriefResult(res, b.Account)
		return nil
	},
}

func printBriefResult(res *brief.Result, account string) {
	switch {
	case res.Book == nil:
		fmt.Printf("no new mail to brief; no brief for %s\n", res.Day)
		return
	case res.Existed:
		fmt.Printf("the brief for %s is already in the library: %s\n", res.Day, res.Book.Path)
	default:
		fmt.Printf("built the brief for %s from %d issue(s): %s\n", res.Day, res.Items, res.Book.Path)
	}
	if res.Queued {
		fmt.Printf("queued for %s\n", account)
	}
}

// briefBuilder configures a brief.Builder from [brief]. A nil store builds
// without queuing; a nil client builds without an overview.
func briefBuilder(cfg *config.Config, db *library.DB, store *kosync.Store, client *ai.Client, logger *slog.Logger) (*brief.Builder, error) {
	_, _, loc, _, err := cfg.Brief.BriefClock()
	if err != nil {
		return nil, err
	}
	if loc == nil {
		loc, err = briefLocation(cfg.Brief)
		if err != nil {
			return nil, err
		}
	}
	b := &brief.Builder{
		DB:          db,
		LibraryRoot: cfg.LibraryRoot,
		StageDir:    filepath.Join(cfg.Paths.Cache, "brief"),
		Title:       cfg.Brief.Title,
		Lookback:    cfg.Brief.Lookback.Duration,
		Location:    loc,
		Log:         logger,
	}
	if client != nil {
		b.Chat = func(ctx context.Context, system, user string, maxTokens int) (string, error) {
			text, _, err := client.Chat(ctx, system, user, maxTokens)
			return text, err
		}
	}
	if store != nil {
		svc := &api.Service{DB: db, Deliveries: store, DefaultUser: cfg.Kosync.User}
		if b.Account, err = svc.DeliveryAccount(cfg.Brief.Account); err != nil {
			return nil, fmt.Errorf("brief: %w", err)
		}
		b.Deliveries = store
	}
	return b, nil
}

// briefLocation is the brief's time zone when no time is set, as for a
// brief built by hand.
func briefLocation(b config.Brief) (*time.Location, error) {
	if b.Timezone == "" {
		return time.Local, nil
	}
	return time.LoadLocation(b.Timezone)
}
