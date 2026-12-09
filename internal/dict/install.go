package dict

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Archive is a WNDB release to install: where it is, and what it must hash to.
type Archive struct {
	URL    string
	SHA256 string // hex, of the whole archive
	Size   int64  // expected bytes, for progress when the server sends no length
}

// Release is the pinned dictionary: Open English WordNet 2025, the WNDB
// ("english-wordnet-2025.zip") asset of the 2025-edition GitHub release.
//
// Open English WordNet over Princeton WordNet 3.1 because it is maintained
// (Princeton's last release was 2011) and its licence is the simpler one to
// honour. The archive is 9.6 MB and unpacks to ~31 MB, of which the files
// shelf keeps are ~25 MB.
//
// Licence: Creative Commons Attribution 4.0 (CC BY 4.0), by the Open English
// WordNet team, derived from Princeton WordNet 3.1 under the WordNet licence.
// CC BY requires attribution wherever definitions are shown: callers display
// Attribution alongside lookups. The licence text itself is kept in the
// header of every installed index and data file.
//
// The hash pins these exact bytes. A new edition is a deliberate change to
// this value, never something a download picks up on its own.
var Release = Archive{
	URL:    "https://github.com/globalwordnet/english-wordnet/releases/download/2025-edition/english-wordnet-2025.zip",
	SHA256: "73355e48f8117a24ca9ebc23ed75b35434e6cd21cc9dd3984e80aff5a5f63636",
	Size:   9618697,
}

// Attribution is the credit CC BY 4.0 asks for, to show with definitions.
const Attribution = "Definitions from Open English WordNet 2025 (https://en-word.net), " +
	"CC BY 4.0, based on Princeton WordNet 3.1."

// stampFile records which archive an install came from, so a newer pinned
// release can tell an install is stale.
const stampFile = "SOURCE"

// maxArchive and maxEntry bound what a download may write to disk. The real
// archive is under 10 MB and its largest file 13 MB; these leave headroom for
// future editions while refusing a zip bomb. Variables so tests can lower them.
var (
	maxArchive int64 = 64 << 20
	maxEntry   int64 = 64 << 20
)

// Installed reports whether dir holds a complete install of the pinned
// release, so `shelf dict install` can skip a download it does not need.
func Installed(dir string) bool {
	return installedFrom(dir, Release)
}

func installedFrom(dir string, a Archive) bool {
	b, err := os.ReadFile(filepath.Join(dir, stampFile))
	if err != nil || !strings.HasPrefix(string(b), a.SHA256) {
		return false
	}
	for _, name := range requiredFiles() {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			return false
		}
	}
	return true
}

// Install downloads the pinned release into dir. progress, if not nil, is
// called as bytes arrive; total is -1 when unknown.
//
// Everything is staged in a sibling directory and moved into place with a
// rename only once the archive has verified and every file has extracted, so
// a failed or interrupted install leaves the previous dictionary, or none,
// never half of one.
func Install(ctx context.Context, dir string, progress func(done, total int64)) error {
	return install(ctx, http.DefaultClient, Release, dir, progress)
}

func install(ctx context.Context, client *http.Client, a Archive, dir string, progress func(done, total int64)) error {
	dir = filepath.Clean(dir)
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	// The stage sits beside dir, not in a temp directory, so the final rename
	// never crosses a filesystem.
	stage, err := os.MkdirTemp(parent, "."+filepath.Base(dir)+"-install-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)

	zipPath := filepath.Join(stage, "archive.zip")
	if err := download(ctx, client, a, zipPath, progress); err != nil {
		return err
	}

	files := filepath.Join(stage, "files")
	if err := os.Mkdir(files, 0o755); err != nil {
		return err
	}
	if err := extract(ctx, zipPath, files); err != nil {
		return err
	}
	stamp := a.SHA256 + "\n" + a.URL + "\n" + Attribution + "\n"
	if err := os.WriteFile(filepath.Join(files, stampFile), []byte(stamp), 0o644); err != nil {
		return err
	}

	// Swap: move any old install aside, move the new one in, then drop the
	// old. If the second rename fails the old one goes back.
	var old string
	if _, err := os.Stat(dir); err == nil {
		old = filepath.Join(stage, "old")
		if err := os.Rename(dir, old); err != nil {
			return err
		}
	}
	if err := os.Rename(files, dir); err != nil {
		if old != "" {
			_ = os.Rename(old, dir)
		}
		return err
	}
	return nil
}

func download(ctx context.Context, client *http.Client, a Archive, dest string, progress func(done, total int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download dictionary: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download dictionary: %s from %s", resp.Status, a.URL)
	}
	total := resp.ContentLength
	if total <= 0 {
		total = a.Size
	}
	if total > maxArchive {
		return fmt.Errorf("download dictionary: archive is %d bytes, over the %d limit", total, maxArchive)
	}
	if total <= 0 {
		total = -1
	}

	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer f.Close()

	h := sha256.New()
	w := io.MultiWriter(f, h, &progressWriter{total: total, fn: progress})
	// One byte past the limit, so an oversized body is detected rather than
	// silently truncated into something that then fails its hash.
	n, err := io.Copy(w, io.LimitReader(resp.Body, maxArchive+1))
	if err != nil {
		return fmt.Errorf("download dictionary: %w", err)
	}
	if n > maxArchive {
		return fmt.Errorf("download dictionary: archive exceeds %d bytes", maxArchive)
	}
	if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, a.SHA256) {
		return fmt.Errorf("download dictionary: checksum mismatch: got sha256 %s, want %s", got, a.SHA256)
	}
	return f.Close()
}

type progressWriter struct {
	done, total int64
	fn          func(done, total int64)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	p.done += int64(len(b))
	if p.fn != nil {
		p.fn(p.done, p.total)
	}
	return len(b), nil
}

// extract copies the WNDB files out of the archive, flat, into dir.
//
// Only the twelve files shelf reads are taken, by base name, and each is
// written to dir/<base>, so no entry name can choose where it lands. An entry
// whose name tries to leave the archive is still refused outright rather than
// quietly flattened: an archive that does that is not the one that was
// pinned, and the hash check should have said so.
func extract(ctx context.Context, zipPath, dir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("open dictionary archive: %w", err)
	}
	defer zr.Close()

	want := map[string]bool{}
	for _, n := range requiredFiles() {
		want[n] = false
	}

	for _, zf := range zr.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := zf.Name
		if unsafeName(name) {
			return fmt.Errorf("dictionary archive: refusing entry %q", name)
		}
		if zf.FileInfo().IsDir() {
			continue
		}
		baseName := path.Base(name)
		done, needed := want[baseName]
		if !needed {
			continue
		}
		// The release nests its files one directory down ("oewn2025/");
		// anything deeper is not part of the database.
		if strings.Count(strings.Trim(name, "/"), "/") > 1 {
			continue
		}
		if done {
			return fmt.Errorf("dictionary archive: %s appears twice", baseName)
		}
		if zf.UncompressedSize64 > uint64(maxEntry) {
			return fmt.Errorf("dictionary archive: %s is too large", baseName)
		}
		if err := extractOne(zf, filepath.Join(dir, baseName)); err != nil {
			return err
		}
		want[baseName] = true
	}

	for n, ok := range want {
		if !ok {
			return fmt.Errorf("dictionary archive: %s missing", n)
		}
	}
	return nil
}

// unsafeName reports a zip entry name that is absolute or climbs out of the
// archive root, in either slash convention.
func unsafeName(name string) bool {
	n := strings.ReplaceAll(name, `\`, "/")
	if strings.HasPrefix(n, "/") || filepath.IsAbs(name) || (len(n) > 1 && n[1] == ':') {
		return true
	}
	for _, part := range strings.Split(n, "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

func extractOne(zf *zip.File, dest string) error {
	rc, err := zf.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	// The header's size can lie; count what actually decompresses.
	n, err := io.Copy(out, io.LimitReader(rc, maxEntry+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("extract %s: %w", zf.Name, err)
	}
	if n > maxEntry {
		return errors.New("dictionary archive: " + path.Base(zf.Name) + " is too large")
	}
	return nil
}
