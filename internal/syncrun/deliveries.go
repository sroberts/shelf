package syncrun

import (
	"context"
	"fmt"
	"strings"

	"github.com/sroberts/shelf/internal/config"
	"github.com/sroberts/shelf/internal/device"
	"github.com/sroberts/shelf/internal/kosync"
	"github.com/sroberts/shelf/internal/library"
	syncpkg "github.com/sroberts/shelf/internal/sync"
	"github.com/sroberts/shelf/internal/target"
)

// BookLookup finds the library book whose file has a hash, or nil.
type BookLookup func(sha256 string) (*library.Book, error)

// IndexLookup is a BookLookup over the library index. Duplicate files share
// a hash and are the same bytes, so any of them answers.
func IndexLookup(db *library.DB) BookLookup {
	return func(sum string) (*library.Book, error) {
		books, err := db.BySHA256(sum)
		if err != nil || len(books) == 0 {
			return nil, err
		}
		return books[0], nil
	}
}

// PinDeliveries adds to the manifest the books dev's reader fetched for itself
// from the deliveries feed, and adds their files to deviceFiles, so the plan
// built next neither uploads a second copy nor treats them as unknown files.
//
// It does nothing for a device with no reader_account and no delivered books
// already pinned. Listing the delivery folder is the only device request it
// makes; a failure there is an error, because planning without it would send
// pinned deliveries again as missing.
func PinDeliveries(ctx context.Context, cfg *config.Config, dev config.Device, client target.Target,
	lookup BookLookup, manifest *syncpkg.Manifest, deviceFiles map[device.Path]device.FileEntry) error {
	if dev.ReaderAccount == "" && !manifest.HasDelivered() {
		return nil
	}

	delivered, err := confirmedDeliveries(cfg, dev.ReaderAccount, lookup)
	if err != nil {
		return err
	}

	dir := device.NewPath(syncpkg.DeliveryDir)
	var listing map[device.Path]device.FileEntry
	if within(dir, device.NewPath(dev.Root)) {
		// The sync root already covers the folder.
		listing = map[device.Path]device.FileEntry{}
		for p, e := range deviceFiles {
			if within(p, dir) {
				listing[p] = e
			}
		}
	} else if listing, err = client.ListRecursive(ctx, dir); err != nil {
		return fmt.Errorf("list %s: %w", dir, err)
	}

	for p, e := range syncpkg.PinDelivered(manifest, listing, delivered) {
		deviceFiles[p] = e
	}
	return nil
}

// confirmedDeliveries is every book the account's reader confirmed saving,
// resolved to the library file it was. A delivery whose book has since left
// the library is skipped: there is nothing for sync to compare it against.
func confirmedDeliveries(cfg *config.Config, account string, lookup BookLookup) ([]syncpkg.Delivered, error) {
	if account == "" || lookup == nil {
		return nil, nil
	}
	store, err := kosync.OpenStore(cfg.Paths.ProgressFile())
	if err != nil {
		return nil, err
	}
	defer store.Close()
	rows, err := store.Deliveries(account, false)
	if err != nil {
		return nil, err
	}

	var out []syncpkg.Delivered
	for _, d := range rows {
		if d.DeliveredAt == 0 {
			continue
		}
		b, err := lookup(d.SHA256)
		if err != nil {
			return nil, err
		}
		if b == nil {
			continue
		}
		out = append(out, syncpkg.Delivered{
			LocalPath:     b.Path,
			SHA256:        b.SHA256,
			Size:          b.Size,
			DocID:         b.DocID,
			FileName:      b.DownloadName(),
			ConfirmedUnix: d.DeliveredAt,
		})
	}
	return out, nil
}

// SyncedTo lists the library files sync placed on the readers that sign in
// as account, keyed by path. Books the reader fetched for itself are left
// out: those are what deliveries already account for.
func SyncedTo(cfg *config.Config, account string) map[string]bool {
	out := map[string]bool{}
	for _, d := range cfg.Devices {
		if d.ReaderAccount == "" || d.ReaderAccount != account {
			continue
		}
		m, err := syncpkg.LoadManifest(cfg.Paths.DeviceStateFile(d.Nickname), d.Nickname, d.Root)
		if err != nil {
			continue // an unreadable manifest only means a possible second copy
		}
		for _, e := range m.Entries {
			if !e.Delivered {
				out[e.LocalPath] = true
			}
		}
	}
	return out
}

// within reports whether p is dir or inside it, ignoring case as the card does.
func within(p, dir device.Path) bool {
	pf, df := p.Fold(), dir.Fold()
	return df == "/" || pf == df || strings.HasPrefix(pf, strings.TrimSuffix(df, "/")+"/")
}
