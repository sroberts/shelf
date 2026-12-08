package opds

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Thumbnails are JPEG now, but an index written before that holds PNGs, and
// both must be labelled as what they are, in the feed and on the wire.
func TestCoverIsServedAsTheTypeItIs(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 4, 6))
	var j, p bytes.Buffer
	jpeg.Encode(&j, img, nil)
	png.Encode(&p, img)

	jb, pb := book(1), book(2)
	jb.Cover, pb.Cover = j.Bytes(), p.Bytes()
	srv := newServer(t, newCatalog(t, jb, pb), nil)

	resp, err := http.Get(srv.URL + "/opds/all")
	if err != nil {
		t.Fatal(err)
	}
	feed, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	for _, tc := range []struct {
		b    string
		want string
	}{{jb.SHA256, "image/jpeg"}, {pb.SHA256, "image/png"}} {
		link := `type="` + tc.want + `" href="` + coverPrefix + tc.b + `"`
		if !strings.Contains(string(feed), link) {
			t.Errorf("feed has no %s", link)
		}
		resp, err := http.Get(srv.URL + thumbPrefix + tc.b)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != tc.want {
			t.Errorf("thumb: %d %q, want 200 %q", resp.StatusCode, resp.Header.Get("Content-Type"), tc.want)
		}
	}
}

func TestCoverTypeNamesOnlyImages(t *testing.T) {
	for _, b := range [][]byte{[]byte("<html><script>alert(1)</script>"), []byte("GIF89a"), {}} {
		if got := coverType(b); got != "application/octet-stream" {
			t.Errorf("coverType(%q) = %q", b, got)
		}
	}
}
