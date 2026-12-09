package kosync

import "errors"

// Aliases maps a library file's path to the other document ids its bytes carry
// on a reader.
//
// A book's own DocID is the partial-MD5 of the file in the library, but sync
// sends prepared bytes: an EPUB optimized for the panel, a PDF converted to
// EPUB. The reader hashes the file it holds, so the progress it pushes is keyed
// by an id shelf never computed from the library. The sync manifest records
// the id of the bytes it sent against the library path, and this is that
// record turned around, so a progress row can find its way back to the book.
type Aliases map[string][]string

// Add records id as another name for the book at path.
func (a Aliases) Add(path, id string) {
	if id == "" || path == "" {
		return
	}
	for _, have := range a[path] {
		if have == id {
			return
		}
	}
	a[path] = append(a[path], id)
}

// IDs returns every document id a book is known by: its own first, then the
// ids of what was sent to each reader. Empty ids are left out.
func (a Aliases) IDs(own, path string) []string {
	var out []string
	if own != "" {
		out = append(out, own)
	}
	for _, id := range a[path] {
		if id != own {
			out = append(out, id)
		}
	}
	return out
}

// Lookup finds a book's progress under any of its ids.
//
// When more than one id has a position — the source read in KOReader and the
// optimized copy on the reader, or two readers with different profiles — the
// most recent wins, since that is where the person actually is.
func (a Aliases) Lookup(byDoc map[string]Progress, own, path string) (Progress, bool) {
	var (
		best  Progress
		found bool
	)
	for _, id := range a.IDs(own, path) {
		p, ok := byDoc[id]
		if !ok {
			continue
		}
		if !found || p.Timestamp > best.Timestamp {
			best, found = p, true
		}
	}
	return best, found
}

// Positions is one user's reading progress together with the aliases needed
// to join it to library books. The zero value has no progress.
//
// Every frontend goes through For rather than indexing ByDoc with a book's own
// DocID: that lookup is exactly the one that misses every optimized or
// converted book.
type Positions struct {
	ByDoc   map[string]Progress
	Aliases Aliases
}

// For returns the progress for the book whose own id is own and whose library
// file is path.
func (p Positions) For(own, path string) (Progress, bool) {
	return p.Aliases.Lookup(p.ByDoc, own, path)
}

// ProgressDeleter is what DeleteProgressAll needs; *Store satisfies it.
type ProgressDeleter interface {
	DeleteProgress(username, document string) error
}

// DeleteProgressAll clears a book's position under every id it is known by:
// the library file's, and those of the bytes each device was sent. Clearing
// only one would leave the reader's own row behind, and the book would still
// show as in progress. It reports ErrNoProgress only when no id had one.
func DeleteProgressAll(s ProgressDeleter, username string, ids []string) error {
	cleared := false
	for _, id := range ids {
		switch err := s.DeleteProgress(username, id); {
		case errors.Is(err, ErrNoProgress):
		case err != nil:
			return err
		default:
			cleared = true
		}
	}
	if !cleared {
		return ErrNoProgress
	}
	return nil
}
