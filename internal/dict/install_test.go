package dict

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type entry struct{ name, body string }

// fixtureZip packs testdata/wordnet the way the release does: one top-level
// directory, plus files shelf does not keep. extra entries are appended.
func fixtureZip(t *testing.T, extra ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name, body string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	for _, n := range requiredFiles() {
		b, err := os.ReadFile(filepath.Join(fixture, n))
		if err != nil {
			t.Fatal(err)
		}
		add("oewn2025/"+n, string(b))
	}
	add("oewn2025/index.sense", "not wanted\n")
	for _, e := range extra {
		add(e.name, e.body)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func serve(t *testing.T, body []byte) (*httptest.Server, Archive) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/wn.zip" {
			http.NotFound(w, r)
			return
		}
		w.Write(body)
	}))
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(body)
	return srv, Archive{URL: srv.URL + "/wn.zip", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body))}
}

// leftovers lists anything in parent besides the install itself, which is
// where a failed install's staging directory would linger.
func leftovers(t *testing.T, parent string) []string {
	t.Helper()
	ents, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		if e.Name() != "wordnet" {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestInstall(t *testing.T) {
	srv, a := serve(t, fixtureZip(t))
	parent := t.TempDir()
	dir := filepath.Join(parent, "wordnet")

	var last, total int64
	err := install(context.Background(), srv.Client(), a, dir, func(d, tot int64) { last, total = d, tot })
	if err != nil {
		t.Fatal(err)
	}
	if last != a.Size || total != a.Size {
		t.Errorf("progress ended at %d/%d, want %d/%d", last, total, a.Size, a.Size)
	}
	if !installedFrom(dir, a) {
		t.Error("installedFrom = false after install")
	}
	if _, err := os.Stat(filepath.Join(dir, "index.sense")); err == nil {
		t.Error("index.sense extracted; only the files Lookup reads should be")
	}
	if l := leftovers(t, parent); len(l) != 0 {
		t.Errorf("staging left behind: %q", l)
	}

	d, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	res, err := d.Lookup("geese")
	d.Close()
	if err != nil || res.Bases[0] != "goose" {
		t.Fatalf("Lookup after install: %+v, %v", res, err)
	}

	// Installing again replaces the old copy in place.
	if err := install(context.Background(), srv.Client(), a, dir, nil); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
	if !installedFrom(dir, a) {
		t.Error("not installed after reinstall")
	}
	if l := leftovers(t, parent); len(l) != 0 {
		t.Errorf("staging left behind after reinstall: %q", l)
	}
}

// failInstall runs an install expected to fail and checks it left nothing:
// no dictionary where there was none, the old one untouched where there was.
func failInstall(t *testing.T, a Archive, srv *httptest.Server, want string) {
	t.Helper()
	parent := t.TempDir()
	dir := filepath.Join(parent, "wordnet")

	err := install(context.Background(), srv.Client(), a, dir, nil)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("install = %v, want an error containing %q", err, want)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("failed install created %s", dir)
	}
	if l := leftovers(t, parent); len(l) != 0 {
		t.Errorf("staging left behind: %q", l)
	}

	// Over an existing install, the old one survives intact.
	good, ga := serve(t, fixtureZip(t))
	if err := install(context.Background(), good.Client(), ga, dir, nil); err != nil {
		t.Fatal(err)
	}
	if err := install(context.Background(), srv.Client(), a, dir, nil); err == nil {
		t.Fatal("second bad install succeeded")
	}
	if !installedFrom(dir, ga) {
		t.Error("a failed install damaged the existing dictionary")
	}
}

func TestInstallChecksumMismatch(t *testing.T) {
	srv, a := serve(t, fixtureZip(t))
	a.SHA256 = strings.Repeat("0", 64)
	failInstall(t, a, srv, "checksum mismatch")
}

func TestInstallRejectsTraversal(t *testing.T) {
	for _, name := range []string{
		"../index.noun",
		"oewn2025/../../evil",
		"/etc/evil",
		`..\evil`,
		"C:/evil",
	} {
		t.Run(name, func(t *testing.T) {
			// The hash matches: a traversal entry must be refused on its
			// own, not only because a checksum happened to catch it.
			srv, a := serve(t, fixtureZip(t, entry{name, "x"}))
			failInstall(t, a, srv, "refusing entry")
		})
	}
}

func TestInstallRejectsOversizedEntry(t *testing.T) {
	old := maxEntry
	maxEntry = 100
	t.Cleanup(func() { maxEntry = old })
	srv, a := serve(t, fixtureZip(t))
	// failInstall's second, "good" install runs under the same limit, so
	// check the first half by hand.
	dir := filepath.Join(t.TempDir(), "wordnet")
	err := install(context.Background(), srv.Client(), a, dir, nil)
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("install = %v, want too large", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Error("oversized install left a dictionary")
	}
}

func TestInstallMissingFile(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("oewn2025/index.noun")
	w.Write([]byte("x\n"))
	zw.Close()
	srv, a := serve(t, buf.Bytes())
	failInstall(t, a, srv, "missing")
}

func TestInstallHTTPError(t *testing.T) {
	srv, a := serve(t, fixtureZip(t))
	a.URL = srv.URL + "/gone.zip"
	failInstall(t, a, srv, "404")
}

func TestInstallCanceled(t *testing.T) {
	srv, a := serve(t, fixtureZip(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dir := filepath.Join(t.TempDir(), "wordnet")
	if err := install(ctx, srv.Client(), a, dir, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("install = %v, want canceled", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Error("canceled install left a dictionary")
	}
}

// The pinned release must stay a well-formed pin: a typo in the hash would
// only show up as every user's install failing.
func TestReleasePinned(t *testing.T) {
	if !strings.HasPrefix(Release.URL, "https://") {
		t.Errorf("Release.URL %q is not HTTPS", Release.URL)
	}
	if b, err := hex.DecodeString(Release.SHA256); err != nil || len(b) != sha256.Size {
		t.Errorf("Release.SHA256 %q is not a SHA-256", Release.SHA256)
	}
	if Release.Size <= 0 || Release.Size > maxArchive {
		t.Errorf("Release.Size %d outside (0, %d]", Release.Size, maxArchive)
	}
}
