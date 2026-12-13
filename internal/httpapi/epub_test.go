package httpapi

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nrynss/sagabreaker/internal/ingest"
)

func bellEPUBBytes(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/epub/the-bell-book.epub")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func traversalEPUB(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	hdr := &zip.FileHeader{Name: "../evil.txt", Method: zip.Deflate,
		Modified: time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)}
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestEpubImportFlow(t *testing.T) {
	offline := new(spy)
	original := http.DefaultTransport
	http.DefaultTransport = offline
	defer func() { http.DefaultTransport = original }()
	_, mux := setup(t)
	committed := bellEPUBBytes(t)
	textRaw, err := os.ReadFile("../../testdata/stories/the-bell-book.txt")
	if err != nil {
		t.Fatal(err)
	}
	textDoc, err := ingest.Parse(textRaw)
	if err != nil {
		t.Fatal(err)
	}

	// Direct EPUB upload: OPF title wins, chapters match the text
	// fixture's order/titles/ranges, source jumps resolve.
	w := send(t, mux, nil, "POST", "/works", "application/epub+zip", string(committed), 201)
	book := read[index](t, w)
	if book.Title != "The Bell Book" || len(book.Chapters) != 4 {
		t.Fatalf("book %+v", book)
	}
	for i, c := range book.Chapters {
		want := textDoc.Chapters[i]
		if c.Title != want.Title || c.Start != want.Start || c.End != want.End {
			t.Fatalf("chapter %d: got %+v want %+v", i, c, want)
		}
	}
	cookie := w.Result().Cookies()[0]
	p := read[passage](t, send(t, mux, cookie, "GET",
		"/works/"+book.ID+"/sessions/"+book.Session+"/source?revision=1&chapter=2", "", "", 200))
	wantExcerpt, err := textDoc.Excerpt(textDoc.Chapters[1].Range)
	if err != nil {
		t.Fatal(err)
	}
	if p.Before != wantExcerpt {
		t.Fatal("EPUB source excerpt differs from text fixture chapter")
	}

	// Reading limit composes with EPUB chapters.
	w = send(t, mux, nil, "POST", "/works?through=2", "application/epub+zip", string(committed), 201)
	limited := read[index](t, w)
	if limited.Through != 2 || len(limited.Chapters) != 2 || limited.Revision != 2 {
		t.Fatalf("limited %+v", limited)
	}

	// Multipart .epub upload (octet-stream part, as browsers send).
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	file, err := mw.CreateFormFile("file", "bell.epub")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(committed); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	w = send(t, mux, nil, "POST", "/works", mw.FormDataContentType(), buf.String(), 201)
	uploaded := read[index](t, w)
	if uploaded.Title != "The Bell Book" || len(uploaded.Chapters) != 4 {
		t.Fatalf("multipart book %+v", uploaded)
	}

	// Malformed EPUBs fail before storage: bad-zip/truncated and
	// wrong-format are 415, a structurally malformed archive 400.
	send(t, mux, nil, "POST", "/works", "application/epub+zip", string(committed[:64]), 415)
	send(t, mux, nil, "POST", "/works", "application/epub+zip", "not a zip", 415)
	send(t, mux, nil, "POST", "/works", "application/epub+zip", string(traversalEPUB(t)), 400)
	// EPUB bytes disguised as plain text stay rejected.
	send(t, mux, nil, "POST", "/works", "text/plain", string(committed), 415)

	if offline.calls.Load() != 0 {
		t.Fatal("EPUB import tried the network")
	}
}

func TestTitleCapCountsRunes(t *testing.T) {
	_, mux := setup(t)
	// 400 runes of a 2-byte character: 800 bytes, within the cap.
	title := strings.Repeat("é", 400)
	body, _ := json.Marshal(map[string]string{"title": title, "text": "Chapter 1\nhello"})
	w := send(t, mux, nil, "POST", "/works", "application/json", string(body), 201)
	if got := read[index](t, w); got.Title != title {
		t.Fatalf("title runes %d, want %d", utf8.RuneCountInString(got.Title), utf8.RuneCountInString(title))
	}
	// 513 runes exceeds the cap regardless of byte length.
	body, _ = json.Marshal(map[string]string{"title": strings.Repeat("é", 513), "text": "Chapter 1\nhello"})
	send(t, mux, nil, "POST", "/works", "application/json", string(body), 400)
}

func TestEpubMultipartRejectsWrongShape(t *testing.T) {
	_, mux := setup(t)
	committed := bellEPUBBytes(t)
	uploadEPUB := func(name string, data []byte, contentType string) (string, string) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		header := make(map[string][]string)
		header["Content-Disposition"] = []string{`form-data; name="file"; filename="` + name + `"`}
		header["Content-Type"] = []string{contentType}
		file, err := mw.CreatePart(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := mw.Close(); err != nil {
			t.Fatal(err)
		}
		return mw.FormDataContentType(), buf.String()
	}
	// A .epub filename with a text part type is not an EPUB upload.
	kind, body := uploadEPUB("bell.epub", committed, "text/plain")
	send(t, mux, nil, "POST", "/works", kind, body, 415)
	// A .txt filename does not smuggle an EPUB archive either.
	kind, body = uploadEPUB("bell.txt", committed, "application/octet-stream")
	send(t, mux, nil, "POST", "/works", kind, body, 415)
	// And a well-formed part type with junk bytes is a bad EPUB.
	kind, body = uploadEPUB("bell.epub", []byte("junk"), "application/epub+zip")
	send(t, mux, nil, "POST", "/works", kind, body, 415)
}
