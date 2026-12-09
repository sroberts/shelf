package api

import (
	"bytes"
	"errors"
	"fmt"
	"image/png"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sroberts/shelf/internal/cover"
	"github.com/sroberts/shelf/internal/dict"
	"github.com/sroberts/shelf/internal/epub"
	"github.com/sroberts/shelf/internal/kosync"
	"github.com/sroberts/shelf/internal/library"
)

// ReaderStore is what the web reader keeps: positions, written through the
// same store the e-reader syncs with, and highlights. It is the progress
// store; nil turns the reader's sync and highlights off.
type ReaderStore interface {
	GetProgress(username, document string) (*kosync.Progress, error)
	PutProgress(username string, p kosync.Progress) (int64, error)
	AddHighlight(username string, h *kosync.Highlight) error
	Highlights(username, book string) ([]kosync.Highlight, error)
	UpdateHighlight(username string, id int64, note, color string) (*kosync.Highlight, error)
	DeleteHighlight(username string, id int64) error
	MoveHighlights(from, to string) error
}

// The web reader's identity in the progress store. A fixed device id, not
// one per browser: the reader on the web is one place to read, like one
// e-reader, and the "opened where you left off on …" message only needs to
// tell it apart from the devices.
const (
	webDevice   = "shelf web"
	webDeviceID = "shelf-web"
)

// Position is a reading position as the reader exchanges it.
type Position struct {
	Progress   string  `json:"progress"`
	Percentage float64 `json:"percentage"`
	Device     string  `json:"device,omitempty"`
	DeviceID   string  `json:"device_id,omitempty"`
	Timestamp  int64   `json:"timestamp"`
}

// PositionResult carries the account the position belongs to, so the reader
// can show whose place it opened at.
type PositionResult struct {
	Account  string    `json:"account"`
	Position *Position `json:"position"`
}

func (s *Service) readerAccount(user, caller string) (string, error) {
	if s.Reader == nil {
		return "", fmt.Errorf("%w: reading positions are not available", ErrUnavailable)
	}
	who, _ := s.progressFor(user, caller)
	if who == "" {
		return "", badRequest("no reader account: pass user, or set [kosync] user in the config")
	}
	return who, nil
}

func (s *Service) bookByID(id int64) (*library.Book, error) {
	b, err := s.DB.ByID(id)
	if errors.Is(err, library.ErrNotFound) {
		return nil, fmt.Errorf("%w: no book with id %d", ErrNotFound, id)
	}
	return b, err
}

// BookPosition returns the newest position any device recorded for a book.
// A book can be known to the progress store under more than one document id
// (the library file's, and that of the bytes a device was sent), so every one
// is read and the newest wins.
func (s *Service) BookPosition(id int64, user, caller string) (*PositionResult, error) {
	who, err := s.readerAccount(user, caller)
	if err != nil {
		return nil, err
	}
	b, err := s.bookByID(id)
	if err != nil {
		return nil, err
	}
	out := &PositionResult{Account: who}
	for _, doc := range s.docIDs(b) {
		p, err := s.Reader.GetProgress(who, doc)
		if errors.Is(err, kosync.ErrNoProgress) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if out.Position == nil || p.Timestamp > out.Position.Timestamp {
			out.Position = &Position{Progress: p.Progress, Percentage: p.Percentage, Device: p.Device, DeviceID: p.DeviceID, Timestamp: p.Timestamp}
		}
	}
	return out, nil
}

// maxProgress bounds a position string: a KOReader XPointer is a short path,
// and the store holds every account's positions.
const maxProgress = 1024

// SetBookPosition records the web reader's place in a book, under every
// document id the book is known by, so whichever copy the e-reader holds
// finds it on its next pull.
func (s *Service) SetBookPosition(id int64, user, caller string, pos Position) (*PositionResult, error) {
	who, err := s.readerAccount(user, caller)
	if err != nil {
		return nil, err
	}
	pos.Progress = strings.TrimSpace(pos.Progress)
	switch {
	case pos.Progress == "":
		return nil, badRequest("progress is required")
	case len(pos.Progress) > maxProgress:
		return nil, badRequest("progress is too long")
	case math.IsNaN(pos.Percentage) || pos.Percentage < 0 || pos.Percentage > 1:
		return nil, badRequest("percentage must be between 0 and 1")
	}
	b, err := s.bookByID(id)
	if err != nil {
		return nil, err
	}
	docs := s.docIDs(b)
	if len(docs) == 0 {
		return nil, fmt.Errorf("%w: book %d has no document id to sync under", ErrNotFound, id)
	}
	var ts int64
	for _, doc := range docs {
		ts, err = s.Reader.PutProgress(who, kosync.Progress{
			Document: doc, Progress: pos.Progress, Percentage: pos.Percentage,
			Device: webDevice, DeviceID: webDeviceID,
		})
		if err != nil {
			return nil, err
		}
	}
	return &PositionResult{Account: who, Position: &Position{
		Progress: pos.Progress, Percentage: pos.Percentage, Device: webDevice, DeviceID: webDeviceID, Timestamp: ts,
	}}, nil
}

// docIDs lists every KOReader document id a book's progress may be stored
// under: its own file's, then those of the bytes devices were sent.
func (s *Service) docIDs(b *library.Book) []string {
	return s.docAliases().IDs(b.DocID, b.Path)
}

// HighlightInput is what a client sends to make a highlight.
type HighlightInput struct {
	Start      string  `json:"start"`
	End        string  `json:"end"`
	Text       string  `json:"text"`
	Note       string  `json:"note"`
	Color      string  `json:"color"`
	Percentage float64 `json:"percentage"`
}

// BookHighlights lists an account's highlights in a book.
func (s *Service) BookHighlights(id int64, user, caller string) ([]kosync.Highlight, error) {
	who, err := s.readerAccount(user, caller)
	if err != nil {
		return nil, err
	}
	b, err := s.bookByID(id)
	if err != nil {
		return nil, err
	}
	return s.Reader.Highlights(who, b.SHA256)
}

// AddHighlight saves a highlight in a book.
func (s *Service) AddHighlight(id int64, user, caller string, in HighlightInput) (*kosync.Highlight, error) {
	who, err := s.readerAccount(user, caller)
	if err != nil {
		return nil, err
	}
	b, err := s.bookByID(id)
	if err != nil {
		return nil, err
	}
	h := &kosync.Highlight{Book: b.SHA256, Start: in.Start, End: in.End, Text: in.Text, Note: in.Note, Color: in.Color, Percentage: in.Percentage}
	if err := s.Reader.AddHighlight(who, h); err != nil {
		return nil, badRequest("%s", strings.TrimPrefix(err.Error(), "kosync: "))
	}
	return h, nil
}

// UpdateHighlight changes a highlight's note and color.
func (s *Service) UpdateHighlight(hid int64, user, caller, note, color string) (*kosync.Highlight, error) {
	who, err := s.readerAccount(user, caller)
	if err != nil {
		return nil, err
	}
	h, err := s.Reader.UpdateHighlight(who, hid, note, color)
	if errors.Is(err, kosync.ErrNoHighlight) {
		return nil, fmt.Errorf("%w: no highlight %d for %s", ErrNotFound, hid, who)
	}
	if err != nil {
		return nil, badRequest("%s", strings.TrimPrefix(err.Error(), "kosync: "))
	}
	return h, nil
}

// DeleteHighlight removes a highlight.
func (s *Service) DeleteHighlight(hid int64, user, caller string) error {
	who, err := s.readerAccount(user, caller)
	if err != nil {
		return err
	}
	if err := s.Reader.DeleteHighlight(who, hid); errors.Is(err, kosync.ErrNoHighlight) {
		return fmt.Errorf("%w: no highlight %d for %s", ErrNotFound, hid, who)
	} else if err != nil {
		return err
	}
	return nil
}

// ---- REST ----

func (s *Server) getPosition(w http.ResponseWriter, r *http.Request, user string) {
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	res, err := s.svc.BookPosition(id, r.URL.Query().Get("user"), user)
	s.respond(w, r, res, err)
}

func (s *Server) putPosition(w http.ResponseWriter, r *http.Request, user string) {
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	var body Position
	if !s.decodeBody(w, r, &body, `body must be {"progress": "...", "percentage": 0.42}`) {
		return
	}
	res, err := s.svc.SetBookPosition(id, r.URL.Query().Get("user"), user, body)
	s.respond(w, r, res, err)
}

func (s *Server) listHighlights(w http.ResponseWriter, r *http.Request, user string) {
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	res, err := s.svc.BookHighlights(id, r.URL.Query().Get("user"), user)
	s.respond(w, r, map[string]any{"highlights": res}, err)
}

func (s *Server) addHighlight(w http.ResponseWriter, r *http.Request, user string) {
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	var body HighlightInput
	if !s.decodeBody(w, r, &body, `body must be {"start", "end", "text"[, "note", "color", "percentage"]}`) {
		return
	}
	h, err := s.svc.AddHighlight(id, r.URL.Query().Get("user"), user, body)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, h)
}

func (s *Server) highlightID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("hid"), 10, 64)
	if err != nil || id <= 0 {
		s.fail(w, r, badRequest("highlight id must be a positive integer"))
		return 0, false
	}
	return id, true
}

func (s *Server) patchHighlight(w http.ResponseWriter, r *http.Request, user string) {
	hid, ok := s.highlightID(w, r)
	if !ok {
		return
	}
	var body struct {
		Note  string `json:"note"`
		Color string `json:"color"`
	}
	if !s.decodeBody(w, r, &body, `body must be {"note": "...", "color": "..."}`) {
		return
	}
	h, err := s.svc.UpdateHighlight(hid, r.URL.Query().Get("user"), user, body.Note, body.Color)
	s.respond(w, r, h, err)
}

func (s *Server) deleteHighlight(w http.ResponseWriter, r *http.Request, user string) {
	hid, ok := s.highlightID(w, r)
	if !ok {
		return
	}
	if err := s.svc.DeleteHighlight(hid, r.URL.Query().Get("user"), user); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Definition is a dictionary answer, with the credit its licence asks for.
type Definition struct {
	dict.Result
	Attribution string `json:"attribution"`
}

// Define looks a word up in the local WordNet. The dictionary is opened on
// first use and kept open; until `shelf dict install` has run it is
// unavailable, and each request looks again, so installing it needs no
// restart.
func (s *Service) Define(word string) (*Definition, error) {
	word = strings.TrimSpace(word)
	if word == "" {
		return nil, badRequest("word is required")
	}
	if len(word) > 100 {
		return nil, badRequest("look up a word or a short phrase")
	}
	d, err := s.dictionary()
	if err != nil {
		return nil, err
	}
	res, err := d.Lookup(word)
	if err != nil && !errors.Is(err, dict.ErrNotFound) {
		return nil, err
	}
	if res.Entries == nil {
		res.Entries = []dict.Entry{}
	}
	return &Definition{Result: res, Attribution: dict.Attribution}, nil
}

func (s *Service) dictionary() (*dict.Dict, error) {
	s.dictMu.Lock()
	defer s.dictMu.Unlock()
	if s.dict != nil {
		return s.dict, nil
	}
	if s.DictDir == "" {
		return nil, fmt.Errorf("%w: no dictionary is configured", ErrUnavailable)
	}
	d, err := dict.Open(s.DictDir)
	if errors.Is(err, dict.ErrNotInstalled) {
		return nil, fmt.Errorf("%w: the dictionary is not installed; run `shelf dict install`", ErrUnavailable)
	}
	if err != nil {
		return nil, err
	}
	s.dict = d
	return d, nil
}

func (s *Server) define(w http.ResponseWriter, r *http.Request, _ string) {
	res, err := s.svc.Define(r.URL.Query().Get("word"))
	s.respond(w, r, res, err)
}

// ReadInfo is what the web reader needs to open a book.
type ReadInfo struct {
	Format string `json:"format"`
	Title  string `json:"title"`
	// Language is the book's BCP 47 language from its metadata, empty when
	// it has none or an unknown one ("und"): the reader marks its pages with
	// it so screen readers pronounce the text right.
	Language string          `json:"language,omitempty"`
	Spine    []ReadSpineItem `json:"spine"`
	TOC      []TOCEntry      `json:"toc"`
	Start    int             `json:"start"`
	Pages    int             `json:"pages,omitempty"`
	Account  string          `json:"account,omitempty"`
	Accounts []string        `json:"accounts"`
}

// TOCEntry is one line of a book's table of contents. The API's own type,
// like Book, so the epub package's field names are not the wire format.
type TOCEntry struct {
	Title    string     `json:"title"`
	Path     string     `json:"path,omitempty"`
	Fragment string     `json:"fragment,omitempty"`
	Children []TOCEntry `json:"children,omitempty"`
}

func tocEntries(in []epub.TOCEntry) []TOCEntry {
	out := make([]TOCEntry, 0, len(in))
	for _, t := range in {
		out = append(out, TOCEntry{Title: t.Title, Path: t.Path, Fragment: t.Fragment, Children: tocEntries(t.Children)})
	}
	return out
}

// ReadSpineItem is one document in an EPUB's reading order.
type ReadSpineItem struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Linear bool   `json:"linear"`
}

// readable formats: the ones the firmware renders and the web reader shows.
// A PDF is converted before it reaches the reader, and a browser opens one
// itself, so the book page offers it as a download instead.
func readable(f library.Format) bool {
	return f == library.FormatEPUB || f == library.FormatTXT || f == library.FormatXTC
}

// ReadInfo describes a book for the reader.
func (s *Service) ReadInfo(id int64, caller string) (*ReadInfo, error) {
	b, err := s.bookByID(id)
	if err != nil {
		return nil, err
	}
	if !readable(b.Format) {
		return nil, badRequest("the reader opens EPUB, TXT and XTC books; download a %s instead", strings.ToUpper(string(b.Format)))
	}
	out := &ReadInfo{Format: string(b.Format), Title: b.DisplayTitle(), Spine: []ReadSpineItem{}, TOC: []TOCEntry{}, Accounts: []string{}}
	if l := strings.TrimSpace(b.Language); l != "" && !strings.EqualFold(l, "und") {
		out.Language = l
	}
	if s.Progress != nil {
		if users, err := s.Progress.Users(); err == nil {
			out.Accounts = users
		}
		out.Account, _ = s.progressFor("", caller)
	}
	switch b.Format {
	case library.FormatEPUB:
		f, err := epub.Open(b.Path)
		if err != nil {
			return nil, fmt.Errorf("%w: the book will not open: %v", ErrBadRequest, err)
		}
		defer f.Close()
		start := -1
		for i, it := range f.Spine() {
			out.Spine = append(out.Spine, ReadSpineItem{Path: it.Path, Size: it.Size, Linear: it.Linear})
			if start < 0 && it.Linear {
				start = i
			}
		}
		out.TOC = tocEntries(f.TOC())
		out.Start = max(start, 0)
	case library.FormatXTC:
		n, err := cover.XTCPageCount(b.Path)
		if err != nil {
			return nil, fmt.Errorf("%w: the book will not open: %v", ErrBadRequest, err)
		}
		out.Pages = n
	}
	return out, nil
}

// resourceCSP is sent with every file served out of a book. sandbox gives
// the document an opaque origin, so a chapter opened directly by its URL
// cannot run script as shelf, read its cookies or call its API; the rest
// keeps it from loading anything from elsewhere.
const resourceCSP = "sandbox; default-src 'none'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; font-src 'self' data:; media-src 'self'"

// servedType is the Content-Type a book's file is sent with. The manifest's
// media type is the book's claim; never let it, or the browser guessing,
// make a file HTML. Media types are case-insensitive, so "Text/HTML" is
// caught too.
func servedType(typ string) string {
	t := strings.ToLower(strings.TrimSpace(typ))
	if t == "" || strings.HasPrefix(t, "text/html") {
		return "application/octet-stream"
	}
	return typ
}

func (s *Server) readInfo(w http.ResponseWriter, r *http.Request, user string) {
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	res, err := s.svc.ReadInfo(id, user)
	s.respond(w, r, res, err)
}

func (s *Server) readResource(w http.ResponseWriter, r *http.Request, _ string) {
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	b, err := s.svc.bookByID(id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if b.Format != library.FormatEPUB {
		s.fail(w, r, badRequest("only an EPUB has files inside it"))
		return
	}
	f, err := epub.Open(b.Path)
	if err != nil {
		s.fail(w, r, fmt.Errorf("%w: the book will not open: %v", ErrBadRequest, err))
		return
	}
	defer f.Close()
	data, typ, err := f.Resource(r.PathValue("path"))
	switch {
	case errors.Is(err, epub.ErrResourceNotFound), errors.Is(err, epub.ErrMissingEntry):
		// A manifest item with no file behind it is as absent as an
		// undeclared one; it is the book's damage, not the server's.
		s.fail(w, r, fmt.Errorf("%w: no such file in book %d", ErrNotFound, id))
		return
	case errors.Is(err, epub.ErrResourceTooLarge):
		s.fail(w, r, badRequest("that file is too large to serve"))
		return
	case err != nil:
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", servedType(typ))
	w.Header().Set("Content-Security-Policy", resourceCSP)
	// Revalidated rather than cached for long: an edit rewrites the book
	// under the same id and paths.
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeContent(w, r, "", time.Unix(b.MTimeUnix, 0), bytes.NewReader(data))
}

func (s *Server) xtcPage(w http.ResponseWriter, r *http.Request, _ string) {
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 0 {
		s.fail(w, r, badRequest("page must be a number from 0"))
		return
	}
	b, err := s.svc.bookByID(id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if b.Format != library.FormatXTC {
		s.fail(w, r, badRequest("only an XTC book has pages"))
		return
	}
	img, err := cover.XTCPage(b.Path, n)
	if errors.Is(err, cover.ErrPageOutOfRange) {
		s.fail(w, r, fmt.Errorf("%w: book %d has no page %d", ErrNotFound, id, n))
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var buf bytes.Buffer
	// Best speed: these are 1- and 2-bit pages, which compress well anyway,
	// and a page turn should not wait on the encoder.
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeContent(w, r, "", time.Unix(b.MTimeUnix, 0), bytes.NewReader(buf.Bytes()))
}

// SearchHit is one place a phrase occurs in a book.
type SearchHit struct {
	Spine      int     `json:"spine"`
	Pointer    string  `json:"pointer"`
	End        string  `json:"end,omitempty"`
	Snippet    string  `json:"snippet"`
	MatchStart int     `json:"match_start"`
	Length     int     `json:"length"`
	Percentage float64 `json:"percentage"`
}

// SearchBook finds a phrase inside an EPUB.
func (s *Service) SearchBook(id int64, q string, limit int) ([]SearchHit, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, badRequest("q is required")
	}
	if len(q) > 200 {
		return nil, badRequest("search for a phrase of 200 characters or fewer")
	}
	b, err := s.bookByID(id)
	if err != nil {
		return nil, err
	}
	if b.Format != library.FormatEPUB {
		return nil, badRequest("searching inside a book works for EPUBs")
	}
	f, err := epub.Open(b.Path)
	if err != nil {
		return nil, fmt.Errorf("%w: the book will not open: %v", ErrBadRequest, err)
	}
	defer f.Close()
	hits, err := f.Search(q, limit)
	if err != nil {
		return nil, err
	}
	out := make([]SearchHit, 0, len(hits))
	for _, h := range hits {
		out = append(out, SearchHit{
			Spine: h.SpineIndex, Pointer: h.XPointer, End: h.XPointerEnd, Snippet: h.Snippet,
			MatchStart: h.MatchStart, Length: h.MatchEnd - h.MatchStart, Percentage: h.Percentage,
		})
	}
	return out, nil
}

func (s *Server) searchBook(w http.ResponseWriter, r *http.Request, _ string) {
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	limit, err := optInt(r.URL.Query().Get("limit"))
	if err != nil || limit < 0 || limit > 500 {
		s.fail(w, r, badRequest("limit must be a number from 1 to 500"))
		return
	}
	if limit == 0 {
		limit = 100
	}
	hits, err := s.svc.SearchBook(id, r.URL.Query().Get("q"), limit)
	s.respond(w, r, map[string]any{"hits": hits}, err)
}
