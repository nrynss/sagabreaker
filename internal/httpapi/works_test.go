package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nrynss/sagabreaker/corpus"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

type spy struct{ calls atomic.Int64 }

func (s *spy) RoundTrip(*http.Request) (*http.Response, error) {
	s.calls.Add(1)
	return nil, errors.New("offline")
}

func setup(t *testing.T) (*store.Store, http.Handler) {
	t.Helper()
	db, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	handler, err := Register(db)
	if err != nil {
		t.Fatal(err)
	}
	return db, handler
}

func send(t *testing.T, mux http.Handler, cookie *http.Cookie, method, path, kind, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.ContentLength = -1 // exercise streaming limits
	if cookie != nil {
		req.AddCookie(cookie)
	}
	req.Header.Set("Content-Type", kind)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("%s %s: got %d, want %d: %.300s", method, path, w.Code, status, w.Body.String())
	}
	if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("cacheable private response")
	}
	return w
}

func read[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var data T
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	return data
}

func TestLocalImportAndNavigation(t *testing.T) {
	offline := new(spy)
	original := http.DefaultTransport
	http.DefaultTransport = offline
	defer func() { http.DefaultTransport = original }()
	_, mux := setup(t)
	const source = "Chapter I. One\r\nCafé 🌊 greeted Lúcia.\r\nChapter II. Secret\r\nSENTINEL"
	body, _ := json.Marshal(map[string]string{"title": "My book", "text": source})
	w := send(t, mux, nil, "POST", "/works", "application/json", string(body), 201)
	book := read[index](t, w)
	if !book.Ready || len(book.Chapters) != 2 || book.Revision != 1 || book.Title != "My book" {
		t.Fatal(book)
	}
	c := w.Result().Cookies()[0]
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || strings.Contains(w.Body.String(), c.Value) {
		t.Fatal("bad cookie")
	}
	base := "/works/" + book.ID + "/sessions/" + book.Session
	query := base + "/source?revision=1&chapter=1"
	get := func(path string, status int) *httptest.ResponseRecorder {
		return send(t, mux, c, "GET", path, "", "", status)
	}
	p := read[passage](t, get(query, 200))
	if p.Before != source[:book.Chapters[0].End] {
		t.Fatal(p)
	}
	pos := strings.Index(source, "Lúcia")
	end := pos + len("Lúcia")
	r := read[passage](t, get(query+fmt.Sprintf("&start=%d&end=%d", pos, end), 200))
	if r.Highlight != "Lúcia" || r.Before+r.Highlight+r.After != p.Before {
		t.Fatal(r)
	}
	for _, suffix := range []string{"&start=-1&end=4", "&start=3", "&start=3&end=3", "&start=0&end=999", "&start=10&end=" + fmt.Sprint(strings.Index(source, "🌊")+1)} {
		get(query+suffix, 416)
	}
	send(t, mux, nil, "GET", query, "", "", 404)
	send(t, mux, nil, "POST", "/works/"+book.ID+"/open", "", "", 404)
	send(t, mux, nil, "POST", base+"/limit", "application/json", `{"through":1,"revision":1}`, 404)
	get(strings.Replace(query, book.ID, book.Session, 1), 404)
	w = send(t, mux, c, "POST", base+"/limit", "application/json", `{"through":1,"revision":1}`, 200)
	limited := read[index](t, w)
	// Every chapter stays in the contents list; the limit does not hide pages.
	if len(limited.Chapters) != 2 || limited.Revision != 2 || limited.Through != 1 || limited.Title != "My book" {
		t.Fatal(limited)
	}
	get(query, 409)
	if past := read[passage](t, get(base+"/source?revision=2&chapter=2", 200)); !strings.Contains(past.Before, "SENTINEL") {
		t.Fatal(past)
	}
	get(base+"/source?revision=2&chapter=3", 416)
	// Search still stops at the limit.
	if hidden := send(t, mux, c, "POST", base+"/find?revision=2", "application/json", `{"quote":"SENTINEL"}`, 200); strings.Contains(hidden.Body.String(), "passage") {
		t.Fatal(hidden.Body)
	}
	get(base+"/source?revision=2&chapter=1&start=0&end="+fmt.Sprint(len(source)), 416)
	result := send(t, mux, c, "POST", base+"/find?revision=2", "application/json", `{"quote":"Lúcia"}`, 200)
	if !strings.Contains(result.Body.String(), `"highlight":"Lúcia"`) || strings.Contains(result.Body.String(), "SENTINEL") {
		t.Fatal(result.Body)
	}
	hidden := read[findResult](t, send(t, mux, c, "POST", base+"/find?revision=2", "application/json", `{"quote":"SENTINEL"}`, 200))
	// The hidden chapter is counted, never quoted.
	if hidden.Status != evidence.Rejected || hidden.Passage != nil || len(hidden.Matches) != 0 || hidden.Beyond != 1 {
		t.Fatal(hidden)
	}
	if offline.calls.Load() != 0 {
		t.Fatal("ingestion tried the network")
	}
}

// TestFindListsMatchesWithinLimit covers the multi-match API: book order,
// snippets and absolute ranges, the reading limit redacting text while
// still counting it, the 50-match cap, and the unchanged single match.
func TestFindListsMatchesWithinLimit(t *testing.T) {
	_, mux := setup(t)
	const source = "Chapter I. One\nDhananjaya spoke.\nDhananjaya answered.\nChapter II. Two\nThe prince Dhananjaya returned.\nChapter III. Three\nSECRET Dhananjaya hidden."
	w := send(t, mux, nil, "POST", "/works", "text/plain", source, 201)
	book := read[index](t, w)
	c := w.Result().Cookies()[0]
	base := "/works/" + book.ID + "/sessions/" + book.Session
	find := func(revision int64, quote string) (*httptest.ResponseRecorder, findResult) {
		w := send(t, mux, c, "POST", fmt.Sprintf("%s/find?revision=%d", base, revision), "application/json", fmt.Sprintf(`{"quote":%q}`, quote), 200)
		return w, read[findResult](t, w)
	}

	_, whole := find(1, "Dhananjaya")
	if whole.Status != evidence.Ambiguous || whole.Passage != nil || len(whole.Matches) != 4 || whole.Total != 4 || whole.Beyond != 0 {
		t.Fatalf("whole book: %+v", whole)
	}
	chapters := []int{1, 1, 2, 3}
	for i, m := range whole.Matches {
		if m.Chapter != chapters[i] || !strings.Contains(m.Snippet, "Dhananjaya") || m.Original.Start >= m.Original.End {
			t.Fatalf("match %d: %+v", i, m)
		}
		if i > 0 && m.Original.Start <= whole.Matches[i-1].Original.Start {
			t.Fatal("matches are not in book order")
		}
	}

	// Through chapter 2: the hidden occurrence is counted, never quoted.
	limited := read[index](t, send(t, mux, c, "POST", base+"/limit", "application/json", `{"through":2,"revision":1}`, 200))
	body, result := find(limited.Revision, "Dhananjaya")
	if result.Status != evidence.Ambiguous || len(result.Matches) != 3 || result.Total != 3 || result.Beyond != 1 {
		t.Fatalf("limited: %+v", result)
	}
	if strings.Contains(body.Body.String(), "SECRET") {
		t.Fatal("hidden text leaked")
	}
	for _, m := range result.Matches {
		if m.Chapter > 2 {
			t.Fatalf("listed beyond the limit: %+v", m)
		}
	}
	// The same words wrapped in model quotation marks list the same
	// matches, and the hidden one is still counted.
	_, quoted := find(limited.Revision, `"Dhananjaya"`)
	if quoted.Status != evidence.Ambiguous || len(quoted.Matches) != 3 || quoted.Total != 3 || quoted.Beyond != 1 {
		t.Fatalf("quoted: %+v", quoted)
	}
	for i := range quoted.Matches {
		if quoted.Matches[i].Original != result.Matches[i].Original {
			t.Fatalf("quoted range %d differs", i)
		}
	}

	// Anchors constrain the hidden count exactly as they constrain the
	// listed matches: only the occurrence whose surroundings agree counts.
	anchored := func(body string) findResult {
		w := send(t, mux, c, "POST", fmt.Sprintf("%s/find?revision=%d", base, limited.Revision), "application/json", body, 200)
		return read[findResult](t, w)
	}
	if hit := anchored(`{"quote":"Dhananjaya","after":"hidden"}`); hit.Beyond != 1 {
		t.Fatalf("anchored beyond count: %+v", hit)
	}
	if miss := anchored(`{"quote":"Dhananjaya","after":"spoke"}`); miss.Beyond != 0 {
		t.Fatalf("anchored beyond count counted an unanchored repeat: %+v", miss)
	}

	// A unique phrase keeps the single-match response exactly as before.
	_, single := find(limited.Revision, "prince")
	if single.Status != evidence.Exact || single.Passage == nil || single.Matches != nil || single.Total != 0 {
		t.Fatalf("single: %+v", single)
	}

	// The cap bounds the list; the total keeps counting.
	many := "Chapter I. Many\n" + strings.Repeat("word ", 60)
	mw := send(t, mux, nil, "POST", "/works", "text/plain", many, 201)
	manyBook := read[index](t, mw)
	mc := mw.Result().Cookies()[0]
	capBase := "/works/" + manyBook.ID + "/sessions/" + manyBook.Session
	capped := read[findResult](t, send(t, mux, mc, "POST", capBase+"/find?revision=1", "application/json", `{"quote":"word"}`, 200))
	if capped.Status != evidence.Ambiguous || len(capped.Matches) != findMatchLimit || capped.Total != 60 {
		t.Fatalf("cap: %d matches, total %d", len(capped.Matches), capped.Total)
	}
	for i := 1; i < len(capped.Matches); i++ {
		if capped.Matches[i].Original.Start <= capped.Matches[i-1].Original.Start {
			t.Fatal("capped list is not in book order")
		}
	}
}

func upload(t *testing.T, name, text string) (string, string) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	file, err := writer.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(file, text); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	return writer.FormDataContentType(), buf.String()
}

func TestUploadAndLimits(t *testing.T) {
	_, mux := setup(t)
	mime, data := upload(t, "Short.txt", "A paragraph without headings.")
	book := read[index](t, send(t, mux, nil, "POST", "/works", mime, data, 201))
	if !book.Chapters[0].Uncertain || book.Title != "Short" || book.Public {
		t.Fatal(book)
	}
	send(t, mux, nil, "POST", "/works?through=1", mime, data, 400)
	for _, tc := range []struct {
		kind, body string
		status     int
	}{
		{"application/pdf", "abc", 415},
		{"text/plain; charset=latin1", "abc", 415},
		{"text/plain", "", 400},
		{"text/plain", "bad\xff", 400},
		{"text/plain", "\x00abc", 415},
		{"application/json", `{"text":"x","public":true}`, 400},
		{"application/json", `{"text":"x"}{}`, 400},
		{"text/plain", strings.Repeat("a", MaxTextBytes+1), 413},
		{"text/plain", strings.Repeat("b", MaxTextBytes+65537), 413},
	} {
		send(t, mux, nil, "POST", "/works", tc.kind, tc.body, tc.status)
	}
	mime, data = upload(t, "book.epub", "utf8")
	send(t, mux, nil, "POST", "/works", mime, data, 415)
	mime, data = upload(t, "book.txt", strings.Repeat("x", MaxTextBytes+1))
	send(t, mux, nil, "POST", "/works", mime, data, 413)
}

func TestPublicEdition(t *testing.T) {
	db, mux := setup(t)
	work, err := db.CreatePublicEdition(t.Context(), "publisher", "SENTINEL", []byte("Chapter I\nHello.\nChapter II. SENTINEL\nWorld."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.IndexWork(t.Context(), "publisher", work.ID); err != nil {
		t.Fatal(err)
	}
	path := "/works/" + work.ID + "/open?through=1"
	one := send(t, mux, nil, "POST", path, "", "", 200)
	two := send(t, mux, nil, "POST", path, "", "", 200)
	a, b := read[index](t, one), read[index](t, two)
	if a.ID != b.ID || a.Session == b.Session || len(a.Chapters) != 2 || a.Through != 1 {
		t.Fatal(a, b)
	}
	source := "/works/" + a.ID + "/sessions/" + a.Session + "/source?revision=2&chapter=1"
	send(t, mux, one.Result().Cookies()[0], "GET", source, "", "", 200)
	send(t, mux, two.Result().Cookies()[0], "GET", source, "", "", 404)
	// The index/open response echoes the stored size for the
	// token estimate line (T9.3).
	if want := len("Chapter I\nHello.\nChapter II. SENTINEL\nWorld."); a.SizeBytes != want {
		t.Fatalf("size_bytes = %d, want %d", a.SizeBytes, want)
	}
	// The index/open response also echoes public visibility (T9.5):
	// the reader auto-starts extraction on open for public works
	// only, so the wire field must be present and true here.
	if !a.Public || !strings.Contains(one.Body.String(), `"public":true`) {
		t.Fatalf("public = %v, body = %s, want true", a.Public, one.Body.String())
	}
}

func TestPublicWorksShelf(t *testing.T) {
	db, mux := setup(t)
	ctx := t.Context()
	// Created out of title order on purpose: the shelf is
	// title-ordered regardless of insertion order.
	zebra, err := db.CreatePublicEdition(ctx, "publisher", "Zebra", []byte("Chapter I\nZ.\nChapter II\nZ2."))
	if err != nil {
		t.Fatal(err)
	}
	alphaText := []byte("Chapter I\nA.")
	alpha, err := db.CreatePublicEdition(ctx, "publisher", "Alpha", alphaText)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []store.Work{zebra, alpha} {
		if _, err := db.IndexWork(ctx, "publisher", w.ID); err != nil {
			t.Fatal(err)
		}
	}
	private, err := db.CreateWork(ctx, "someone", "Private diary", []byte("Chapter I\nSecret."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.IndexWork(ctx, "someone", private.ID); err != nil {
		t.Fatal(err)
	}
	// No cookie required or minted for the catalogue read.
	w := send(t, mux, nil, "GET", "/works/public", "", "", 200)
	var shelf struct {
		Works []publicWork `json:"works"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &shelf); err != nil {
		t.Fatal(err)
	}
	if len(shelf.Works) != 2 {
		t.Fatalf("shelf = %+v, want the two public editions only", shelf.Works)
	}
	if shelf.Works[0].ID != alpha.ID || shelf.Works[0].Title != "Alpha" ||
		shelf.Works[0].SizeBytes != len(alphaText) || shelf.Works[0].ChapterCount != 1 {
		t.Fatalf("first shelf row = %+v", shelf.Works[0])
	}
	if shelf.Works[1].ID != zebra.ID || shelf.Works[1].ChapterCount != 2 {
		t.Fatalf("second shelf row = %+v", shelf.Works[1])
	}
	if strings.Contains(w.Body.String(), "Private diary") || strings.Contains(w.Body.String(), private.ID) {
		t.Fatal("private work leaked into the public shelf")
	}
}

type disconnected struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w disconnected) Write(p []byte) (int, error) {
	w.cancel()
	return 0, io.ErrClosedPipe
}

func TestFailedImportCleanup(t *testing.T) {
	root := t.TempDir()
	db, err := store.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	dir := filepath.Join(root, "sagabreaker")
	conn, err := sql.Open("sqlite", filepath.Join(dir, "sagabreaker.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	mux, err := Register(db)
	if err != nil {
		t.Fatal(err)
	}
	const text = "Chapter I\nPrivate text"
	checkEmpty := func() {
		t.Helper()
		for _, table := range []string{"works", "volumes", "chapters", "reading_sessions", "media"} {
			var n int
			if err := conn.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != 0 {
				t.Fatalf("%s count=%d err=%v", table, n, err)
			}
		}
		files, err := os.ReadDir(filepath.Join(dir, "originals"))
		if err != nil || len(files) != 0 {
			t.Fatalf("remaining originals %v, %v", files, err)
		}
	}
	for _, step := range []string{"INSERT ON chapters", "INSERT ON reading_sessions", "UPDATE ON reading_sessions"} {
		if _, err := conn.Exec("CREATE TRIGGER interrupt BEFORE " + step + " BEGIN SELECT RAISE(ABORT,'interrupted'); END"); err != nil {
			t.Fatal(err)
		}
		send(t, mux, nil, "POST", "/works?through=1", "text/plain", text, 500)
		checkEmpty()
		if _, err := conn.Exec("DROP TRIGGER interrupt"); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, "POST", "/works", strings.NewReader(text))
	req.Header.Set("Content-Type", "text/plain")
	mux.ServeHTTP(disconnected{httptest.NewRecorder(), cancel}, req)
	if ctx.Err() == nil {
		t.Fatal("did not reach delivery")
	}
	checkEmpty()

	w := send(t, mux, nil, "POST", "/works", "text/plain", text, 201)
	book := read[index](t, w)
	cookie := w.Result().Cookies()[0]
	if _, err := conn.Exec("CREATE TRIGGER interrupt BEFORE INSERT ON reading_sessions BEGIN SELECT RAISE(ABORT,'interrupted'); END"); err != nil {
		t.Fatal(err)
	}
	send(t, mux, cookie, "POST", "/works/"+book.ID+"/open", "", "", 500)
	path := "/works/" + book.ID + "/sessions/" + book.Session + "/source?chapter=1&revision=1"
	if got := read[passage](t, send(t, mux, cookie, "GET", path, "", "", 200)); got.Before != text {
		t.Fatal("existing book lost")
	}
}

func TestScopedPreambleNavigation(t *testing.T) {
	_, mux := setup(t)
	const header = "*** START OF THE PROJECT GUTENBERG EBOOK TEST ***\n"
	const intro = "Prologue\nPréamble text.\n"
	const first = "Chapter I\nHere.\n"
	const second = "Volume II\nPreface.\nChapter II\nLater."
	const src = header + intro + first + second + "\n*** END OF THE PROJECT GUTENBERG EBOOK TEST ***"
	w := send(t, mux, nil, "POST", "/works?through=1", "text/plain", src, 201)
	book := read[index](t, w)
	if book.Chapters[0].Start != len(header+intro) {
		t.Fatal("changed chapter heading offset")
	}
	c := w.Result().Cookies()[0]
	base := "/works/" + book.ID + "/sessions/" + book.Session
	query := base + "/source?revision=2&chapter=1"
	p := read[passage](t, send(t, mux, c, "GET", query, "", "", 200))
	if p.Before != intro+first {
		t.Fatalf("wrong chapter %q", p.Before)
	}
	send(t, mux, c, "GET", query+"&start=0&end=3", "", "", 416)
	find := func(quote string) evidence.Result {
		return read[evidence.Result](t, send(t, mux, c, "POST", base+"/find?revision=2", "application/json", fmt.Sprintf(`{"quote":%q}`, quote), 200))
	}
	for _, q := range []string{"GUTENBERG", "Preface", "Later"} {
		if find(q).Status != evidence.Rejected {
			t.Fatalf("leaked %s", q)
		}
	}
	m := find("Préamble text").Passage
	if m == nil || m.Chapter != 1 || m.Original.Start != strings.Index(src, "Préamble") {
		t.Fatal(m)
	}
	path := query + fmt.Sprintf("&start=%d&end=%d", m.Original.Start, m.Original.End)
	got := read[passage](t, send(t, mux, c, "GET", path, "", "", 200))
	if got.Highlight != "Préamble text" || got.Before+got.Highlight+got.After != intro+first {
		t.Fatal(got)
	}
	send(t, mux, c, "POST", base+"/limit", "application/json", `{"through":0,"revision":2}`, 200)
	got = read[passage](t, send(t, mux, c, "GET", base+"/source?revision=3&chapter=2", "", "", 200))
	if got.Before != second+"\n" {
		t.Fatalf("volume preamble lost: %q", got.Before)
	}
}

// TestOpenReindexesFallbackIndex (T9.13): a Bible stored before its layout
// was understood has one uncertain chapter in the table, so the shelf says
// one chapter and "through chapter 2" is refused. Opening it upgrades the
// stored index once (the startup sweep does the same for the shelf).
func TestOpenReindexesFallbackIndex(t *testing.T) {
	root := t.TempDir()
	db, err := store.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	books, err := corpus.Load(os.DirFS("../.."))
	if err != nil {
		t.Fatal(err)
	}
	pub, err := db.CreatePublicEdition(t.Context(), "publisher", "Bible", books["holy-bible"])
	if err != nil {
		t.Fatal(err)
	}
	d, err := db.IndexWork(t.Context(), "publisher", pub.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Rewrite to the pre-T9.13 state through a second connection.
	raw, err := sql.Open("sqlite", "file:"+filepath.Join(root, "sagabreaker", "sagabreaker.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`DELETE FROM chapters WHERE work_id=?`, pub.ID); err != nil {
		t.Fatal(err)
	}
	v := d.Volumes[0]
	if _, err := raw.Exec(`INSERT INTO chapters(work_id,ordinal,volume,title,start_byte,end_byte,uncertain) VALUES(?,1,1,'Full text',?,?,1)`, pub.ID, v.Start, v.End); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	mux, err := Register(db)
	if err != nil {
		t.Fatal(err)
	}
	shelf := func() int {
		w := send(t, mux, nil, "GET", "/works/public", "", "", 200)
		var out struct {
			Works []publicWork `json:"works"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Works) != 1 {
			t.Fatalf("%v %s", err, w.Body.String())
		}
		return out.Works[0].ChapterCount
	}
	if n := shelf(); n != 1 {
		t.Fatalf("seeded shelf count %d", n)
	}
	got := read[index](t, send(t, mux, nil, "POST", "/works/"+pub.ID+"/open?through=2", "", "", 200))
	if got.Through != 2 || len(got.Chapters) != 66 {
		t.Fatalf("open through 2: %+v", got)
	}
	if n := shelf(); n != 66 {
		t.Fatalf("shelf count %d after open", n)
	}
	send(t, mux, nil, "POST", "/works/"+pub.ID+"/open?through=67", "", "", 400)
}

// TestOpenReturnsTokenEstimate (T9.13): the open response carries the Go
// estimate for the whole book, script aware and independent of the limit.
func TestOpenReturnsTokenEstimate(t *testing.T) {
	db, mux := setup(t)
	latin := "Chapter I\n" + strings.Repeat("The sea was calm. ", 100) + "\nChapter II\nEnd."
	cyr := "Chapter I\n" + strings.Repeat("Море было спокойно. ", 100) + "\nChapter II\nКонец."
	for name, text := range map[string]string{"latin": latin, "cyrillic": cyr} {
		work, err := db.CreatePublicEdition(t.Context(), "publisher", name, []byte(text))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.IndexWork(t.Context(), "publisher", work.ID); err != nil {
			t.Fatal(err)
		}
		l, o := savant.ScriptBytes(text)
		want := savant.EstimateTokens(l, o)
		for _, path := range []string{"/open", "/open?through=1"} {
			got := read[index](t, send(t, mux, nil, "POST", "/works/"+work.ID+path, "", "", 200))
			// The body may start after a preamble, so allow the heading line.
			if got.EstimatedTokens < want-40 || got.EstimatedTokens > want {
				t.Errorf("%s %s: estimated_tokens %d, want about %d", name, path, got.EstimatedTokens, want)
			}
		}
		if name == "cyrillic" && want < 2*len(text)/3 {
			t.Fatalf("cyrillic estimate %d is not script aware for %d bytes", want, len(text))
		}
	}
}

// A book over the old 5 MiB limit uploads and opens, and only a few large
// uploads are held in memory at once.
func TestLargeUpload(t *testing.T) {
	db, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h, err := Register(db)
	if err != nil {
		t.Fatal(err)
	}
	book := strings.Repeat("Chapter 1. One\n\n"+strings.Repeat("A long line of story text.\n", 40_000), 6)
	if len(book) <= 6<<20 {
		t.Fatal("book too small for this test")
	}
	post := func() *httptest.ResponseRecorder {
		mime, data := upload(t, "book.txt", book)
		r := httptest.NewRequest("POST", "/works", strings.NewReader(data))
		r.Header.Set("Content-Type", mime)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := post(); w.Code != 201 && w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for range cap(largeUploads) {
		largeUploads <- struct{}{}
	}
	w := post()
	for range cap(largeUploads) {
		<-largeUploads
	}
	if w.Code != 503 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("busy: %d %s", w.Code, w.Body)
	}
	if w := post(); w.Code >= 300 {
		t.Fatalf("after: %d %s", w.Code, w.Body)
	}
}
