package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/sroberts/shelf/internal/api"
	"github.com/sroberts/shelf/internal/kosync"
)

// deliveryService is the API's delivery logic over the progress store, so
// the CLI and the server apply the same rules (EPUB only, which account by
// default) rather than two copies of them. Opened directly, like `shelf
// user`, so it works whether or not `shelf serve` is running.
func (a *app) deliveryService() (*api.Service, *kosync.Store, error) {
	cfg, err := a.config()
	if err != nil {
		return nil, nil, err
	}
	db, err := a.index()
	if err != nil {
		return nil, nil, err
	}
	store, err := a.progressStore()
	if err != nil {
		return nil, nil, err
	}
	return &api.Service{DB: db, Deliveries: store, DefaultUser: cfg.Kosync.User}, store, nil
}

var cmdDeliver = &command{
	name:    "deliver",
	summary: "queue a book for a reader to fetch the next time it checks in",
	usage:   "deliver BOOK [--account NAME] [--json]",
	run: func(_ context.Context, a *app, args []string) error {
		fs := newFlagSet("deliver")
		account := fs.String("account", "", "reader account (default: [kosync] user, or the only account)")
		asJSON := fs.Bool("json", false, "print JSON")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return fmt.Errorf("%w: expected one book", errUsage)
		}
		svc, store, err := a.deliveryService()
		if err != nil {
			return err
		}
		defer store.Close()
		b, err := resolveBook(svc.DB, fs.Arg(0))
		if err != nil {
			return err
		}
		res, err := svc.DeliverBook(*account, b)
		if err != nil {
			return plainError(err)
		}
		if *asJSON {
			return emitJSON(res)
		}
		d := res.Delivery
		if !res.Queued {
			fmt.Printf("%s is already waiting for %s (delivery %d, %s)\n", d.Title, d.Account, d.ID, d.Status)
			return nil
		}
		fmt.Printf("queued %s for %s (delivery %d)\n", d.Title, d.Account, d.ID)
		fmt.Println("The reader fetches it from the catalog the next time it checks in.")
		return nil
	},
}

var cmdDeliveries = &command{
	name:    "deliveries",
	summary: "list books queued for readers, or cancel one",
	usage:   "deliveries [--account NAME] [--status all|pending|sent|delivered] [--json] | deliveries cancel ID",
	run: func(_ context.Context, a *app, args []string) error {
		if len(args) > 0 && (args[0] == "cancel" || args[0] == "rm") {
			return deliveriesCancel(a, args[1:])
		}
		fs := newFlagSet("deliveries")
		account := fs.String("account", "", "only this account's (default: every account's)")
		status := fs.String("status", "all", "all, pending (includes sent), sent, or delivered")
		asJSON := fs.Bool("json", false, "print JSON")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return fmt.Errorf("%w: unexpected argument %q", errUsage, fs.Arg(0))
		}
		svc, store, err := a.deliveryService()
		if err != nil {
			return err
		}
		defer store.Close()
		list, err := svc.ListDeliveries(*account, *status)
		if err != nil {
			return plainError(err)
		}
		if *asJSON {
			return emitJSON(map[string]any{"deliveries": list})
		}
		if len(list) == 0 {
			fmt.Println("no deliveries")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tACCOUNT\tSTATUS\tQUEUED\tATTEMPTS\tTITLE")
		for _, d := range list {
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%d\t%s\n", d.ID, d.Account, d.Status,
				time.Unix(d.EnqueuedAt, 0).Format("2006-01-02 15:04"), d.Attempts, d.Title)
		}
		return w.Flush()
	},
}

func deliveriesCancel(a *app, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("%w: expected one delivery id", errUsage)
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || id <= 0 {
		return fmt.Errorf("%w: %q is not a delivery id", errUsage, args[0])
	}
	svc, store, err := a.deliveryService()
	if err != nil {
		return err
	}
	defer store.Close()
	if err := svc.CancelDelivery(id); err != nil {
		return plainError(err)
	}
	fmt.Printf("cancelled delivery %d\n", id)
	return nil
}

// plainError drops the API's status word from an error ("bad request: ...")
// so the CLI prints only the sentence a person can act on.
func plainError(err error) error {
	for _, sentinel := range []error{api.ErrBadRequest, api.ErrNotFound, api.ErrUnavailable} {
		if errors.Is(err, sentinel) {
			return errors.New(strings.TrimPrefix(err.Error(), sentinel.Error()+": "))
		}
	}
	return err
}
