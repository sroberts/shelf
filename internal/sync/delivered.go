package sync

import (
	"strings"

	"github.com/sroberts/shelf/internal/device"
)

// DeliveryDir is where the reader saves the books it fetches from shelf's
// deliveries feed. On a FAT32 card it is the same folder as ShelfDir, which
// differs only in case.
const DeliveryDir = "/Shelf"

// Delivered is a book the reader confirmed saving from its deliveries feed.
type Delivered struct {
	// LocalPath is the library file, the book's identity in the manifest.
	LocalPath string
	// SHA256 and Size describe the bytes the catalog served: the library
	// file itself, never an optimized copy.
	SHA256 string
	Size   int64
	DocID  string
	// FileName is the name the catalog offered the book under. The reader
	// cleans it for its own card, so it is a first guess, not a promise.
	FileName string
	// ConfirmedUnix is when the reader acknowledged it.
	ConfirmedUnix int64
}

// PinDelivered records, in m, where the books the reader fetched for itself
// sit on its card, so the planner treats them as books it placed. listing is
// the device's DeliveryDir, as ListRecursive returns it.
//
// It returns the listing entries of every delivered book now pinned, for the
// caller to add to the device listing it plans against. Only those: other
// files under DeliveryDir include shelf's own state, and a file the planner
// had not been shown can never be reported as an orphan, or deleted as one.
//
// A book is found by the name the catalog offered, ignoring case, and then,
// because the reader may shorten or clean that name, by being the only
// unclaimed file there of exactly its size. A delivered book already in the
// manifest, from a sync or an earlier delivery, is left where it is. A pinned
// delivery whose file is gone was deleted on the reader, and is forgotten
// rather than sent again.
func PinDelivered(m *Manifest, listing map[device.Path]device.FileEntry, delivered []Delivered) map[device.Path]device.FileEntry {
	out := map[device.Path]device.FileEntry{}

	byFold := make(map[string]device.Path, len(listing))
	for p, e := range listing {
		if !e.IsDirectory {
			byFold[p.Fold()] = p
		}
	}

	// Paths some entry already holds, so two books never share one file.
	claimed := map[string]bool{}
	kept := m.Entries[:0]
	for _, e := range m.Entries {
		if e.Delivered {
			p, ok := byFold[device.NewPath(e.DevicePath).Fold()]
			if !ok {
				continue // deleted on the reader
			}
			out[p] = listing[p]
		}
		claimed[device.NewPath(e.DevicePath).Fold()] = true
		kept = append(kept, e)
	}
	m.Entries = kept

	byLocal := m.ByLocalPath()
	for _, d := range delivered {
		if _, placed := byLocal[d.LocalPath]; placed {
			continue
		}
		p, ok := findDelivered(listing, byFold, claimed, d)
		if !ok {
			continue
		}
		claimed[p.Fold()] = true
		out[p] = listing[p]
		m.Put(Entry{
			SHA256:       d.SHA256,
			DevicePath:   p.String(),
			DeviceSize:   listing[p].Size,
			LocalPath:    d.LocalPath,
			UploadedUnix: d.ConfirmedUnix,
			DocID:        d.DocID,
			Delivered:    true,
		})
		byLocal = m.ByLocalPath()
	}
	return out
}

// findDelivered locates one delivered book in the listing.
func findDelivered(listing map[device.Path]device.FileEntry, byFold map[string]device.Path,
	claimed map[string]bool, d Delivered) (device.Path, bool) {
	if d.FileName != "" {
		want := device.NewPath(DeliveryDir).Join(d.FileName).Fold()
		if p, ok := byFold[want]; ok && !claimed[want] && listing[p].Size == d.Size {
			return p, true
		}
	}

	// The reader cleaned the name. Accept a file of the same size only when
	// it is the only candidate: guessing between two would pin one book to
	// another's file.
	var matches []device.Path
	for p, e := range listing {
		if e.IsDirectory || claimed[p.Fold()] || e.Size != d.Size {
			continue
		}
		if !strings.EqualFold(pathExt(p), pathExt(device.NewPath(d.FileName))) {
			continue
		}
		matches = append(matches, p)
	}
	if len(matches) != 1 {
		return "", false
	}
	return matches[0], true
}

// pathExt is a path's extension, dot included.
func pathExt(p device.Path) string {
	base := p.Base()
	if i := strings.LastIndexByte(base, '.'); i > 0 {
		return base[i:]
	}
	return ""
}

// HasDelivered reports whether any entry is a book the reader fetched itself.
func (m *Manifest) HasDelivered() bool {
	for _, e := range m.Entries {
		if e.Delivered {
			return true
		}
	}
	return false
}
