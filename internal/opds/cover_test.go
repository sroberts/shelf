package opds

import (
	"bytes"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"strings"
	"testing"
)

// The feed and the cover response both name the stored image's real type.
// Thumbnails are JPEG now; a feed still saying image/png would mislabel them.
func TestCoverIsServedWithItsStoredType(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 6)), nil); err != nil {
		t.Fatal(err)
	}
	b := book(1)
	b.Cover = buf.Bytes()
	srv := newServer(t, newCatalog(t, b, book(2)), nil)

	resp, err := http.Get(srv.URL + "/opds/all")
	if err != nil {
		t.Fatal(err)
	}
	feed, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if n := strings.Count(string(feed), `type="image/jpeg"`); n != 2 {
		t.Errorf("feed has %d image/jpeg links, want image and thumbnail for the one covered book", n)
	}
	if strings.Contains(string(feed), "image/png") {
		t.Error("feed still labels a cover image/png")
	}

	resp, err = http.Get(srv.URL + coverPrefix + b.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cover: %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("content type %q, want image/jpeg", ct)
	}
	if !bytes.Equal(body, buf.Bytes()) {
		t.Error("served bytes differ from the stored cover")
	}

	resp, err = http.Get(srv.URL + coverPrefix + book(2).SHA256)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("coverless book: %d, want 404", resp.StatusCode)
	}
}

func TestCoverTypeNamesOnlyImages(t *testing.T) {
	for _, b := range [][]byte{[]byte("<html><script>alert(1)</script>"), []byte("GIF89a"), {}} {
		if got := coverType(b); got != "application/octet-stream" {
			t.Errorf("coverType(%q) = %q", b, got)
		}
	}
}
