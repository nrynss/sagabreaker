package stream_test

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nrynss/keel/wire"
	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/httpapi"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

type provider struct {
	started, release chan struct{}
	calls            atomic.Int32
}

func (p *provider) RoundTrip(r *http.Request) (*http.Response, error) {
	if p.calls.Add(1) == 1 {
		close(p.started)
	}
	select {
	case <-r.Context().Done():
		r.Body.Close()
		return nil, r.Context().Err()
	case <-p.release:
		return (savant.QuestionFixture{}).RoundTrip(r)
	}
}

type server struct {
	*http.ServeMux
	cookie            *http.Cookie
	ctx               context.Context
	post, limit, body string
	api               *httpapi.QuestionAPI
	db                *store.Store
}

func setup(t *testing.T, root string, p *provider) *server {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	db, err := store.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	rates, err := store.NewRates(savant.Model, 1, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	admission, err := analysis.NewAdmission(db, analysis.AdmissionConfig{Rates: rates, Slots: 1, PerMinute: 60000, Provider: savant.Config{APIKey: "offline", Transport: p}})
	if err != nil {
		t.Fatal(err)
	}
	s := &server{ServeMux: http.NewServeMux(), ctx: ctx, db: db}
	s.api, err = httpapi.RegisterReader(s.ServeMux, db, admission, "test-pass")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.api.Close)
	return s
}

func (s *server) request(method, path, body string) *http.Request {
	r := httptest.NewRequestWithContext(s.ctx, method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Idempotency-Key", "once")
	r.Header.Set("X-Passcode", "test-pass")
	if s.cookie != nil {
		r.AddCookie(s.cookie)
	}
	return r
}
func (s *server) send(t *testing.T, r *http.Request, status int) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s %s: %d want %d: %s", r.Method, r.URL.Path, w.Code, status, w.Body)
	}
	return w
}

func (s *server) upload(t *testing.T) {
	t.Helper()
	src, err := os.ReadFile("../../testdata/stories/the-bell-book.txt")
	if err != nil {
		t.Fatal(err)
	}
	r := s.request("POST", "/works?through=2", string(src))
	r.Header.Set("Content-Type", "text/plain")
	w := s.send(t, r, 201)
	s.cookie = w.Result().Cookies()[0]
	var book struct {
		ID, Session string
		Revision    int64
	}
	if err := json.Unmarshal(w.Body.Bytes(), &book); err != nil {
		t.Fatal(err)
	}
	s.post = "/works/" + book.ID + "/questions"
	s.limit = "/works/" + book.ID + "/sessions/" + book.Session + "/limit"
	s.body = fmt.Sprintf(`{"session_id":%q,"scope_revision":%d,"question":"Where is Teo?"}`, book.Session, book.Revision)
}

func (s *server) create(t *testing.T) string {
	t.Helper()
	w := s.send(t, s.request("POST", s.post, s.body), 202)
	var q struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &q); err != nil || q.ID == "" || w.Header().Get("Location") != "/questions/"+q.ID {
		t.Fatal(w.Body)
	}
	return "/questions/" + q.ID
}

func (s *server) get(t *testing.T, url string) store.Question {
	t.Helper()
	w := s.send(t, s.request("GET", url, ""), 200)
	var snapshot store.Question
	if err := json.Unmarshal(w.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func (s *server) await(t *testing.T, url, state string) store.Question {
	t.Helper()
	for {
		snapshot := s.get(t, url)
		if snapshot.State == state {
			return snapshot
		}
		select {
		case <-s.ctx.Done():
			t.Fatalf("latest question %v", snapshot)
		case <-time.After(time.Millisecond):
		}
	}
}

type onHeaders struct {
	*httptest.ResponseRecorder
	setup func()
}

func (w onHeaders) WriteHeader(code int) {
	w.ResponseRecorder.WriteHeader(code)
	w.setup()
}

func TestSnapshotSetupAndBrokerRestart(t *testing.T) {
	root := t.TempDir()
	p := &provider{started: make(chan struct{}), release: make(chan struct{})}
	s := setup(t, root, p)
	s.upload(t)
	url := s.create(t)
	select {
	case <-p.started:
	case <-s.ctx.Done():
		t.Fatal("not started")
	}
	if s.create(t) != url {
		t.Fatal("different duplicate ID")
	}
	s.send(t, s.request("POST", s.post, strings.ReplaceAll(s.body, "Teo", "Mina")), 409)
	var first, last store.Question
	// Publish after subscription, before the very first flush. No network
	// timing assumptions or duplicate POSTs during reconnect.
	w := onHeaders{httptest.NewRecorder(), func() {
		first = s.get(t, url)
		close(p.release)
		last = s.await(t, url, "complete")
	}}
	s.ServeHTTP(w, s.request("GET", url+"/events", ""))
	if s.ctx.Err() != nil || w.Code != 200 || !w.Flushed || w.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatal(w.Code, w.Body)
	}
	if first.State != "running" || last.Answer != "Teo is still in Reykjavík" {
		t.Fatal(first, last)
	}
	read := bufio.NewReader(w.Body)
	reset, err := wire.ReadEvent(read)
	if err != nil || reset.Event != "reset" || fmt.Sprint(reset.ID) != "0" {
		t.Fatal(reset, err)
	}
	var events []string
	for {
		frame, err := wire.ReadEvent(read)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		var d store.QuestionDelta
		if err := json.Unmarshal(frame.Data, &d); err != nil || d.Kind != frame.Event || d.Revision != first.Revision+1 {
			t.Fatal(d, err)
		}
		first.Revision = d.Revision
		first.Answer += d.Text
		events = append(events, d.Kind)
	}
	if strings.Join(events, ",") != "citations,text,citations,complete" || first.Answer != last.Answer || first.Revision != last.Revision {
		t.Fatal(events, first, last)
	}
	s.api.Close()
	next := setup(t, root, p)
	next.cookie = s.cookie
	next.post, next.body = s.post, s.body
	r := next.request("GET", url+"/events", "")
	r.Header.Set("Last-Event-ID", "1")
	stream := next.send(t, r, 200)
	read = bufio.NewReader(stream.Body)
	for _, name := range []string{"reset", "complete"} {
		f, err := wire.ReadEvent(read)
		if err != nil || f.Event != name {
			t.Fatal(f, err)
		}
	}
	after := next.get(t, url)
	if next.create(t) != url || after.Answer != last.Answer || after.Revision != last.Revision || p.calls.Load() != 1 {
		t.Fatal(after, p.calls.Load())
	}
	charge, err := next.db.Charge(next.ctx, last.ID)
	if err != nil || charge.Actual == nil || *charge.Actual != 148 {
		t.Fatal(charge, err)
	}
}

func TestGateOwnershipAndStop(t *testing.T) {
	p := &provider{started: make(chan struct{}), release: make(chan struct{})}
	s := setup(t, t.TempDir(), p)
	s.upload(t)
	// The work's owner (anonymous saga_reader cookie) needs no
	// passcode under the final gate policy (T9.4): rate limit only.
	r := s.request("POST", s.post, s.body)
	r.Header.Del("X-Passcode")
	s.send(t, r, 202)
	r = s.request("POST", s.post, s.body)
	r.Header.Del("Idempotency-Key")
	s.send(t, r, 400)
	r = s.request("POST", s.post, s.body)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	s.send(t, r, 403)
	r = s.request("POST", s.post, s.body)
	r.Header.Del("Cookie")
	s.send(t, r, 404)
	url := s.create(t)
	select {
	case <-p.started:
	case <-s.ctx.Done():
		t.Fatal("not started")
	}
	for _, suffix := range []string{"", "/events", "/stop"} {
		method := "GET"
		if suffix == "/stop" {
			method = "POST"
		}
		r = s.request(method, url+suffix, "")
		r.Header.Del("Cookie")
		s.send(t, r, 404)
	}
	s.send(t, s.request("POST", url+"/stop", ""), 204)
	s.await(t, url, "failed")
	if s.create(t) != url || p.calls.Load() != 1 {
		t.Fatal("replayed canceled call")
	}
}

func TestScopeChangeClosesStream(t *testing.T) {
	p := &provider{started: make(chan struct{}), release: make(chan struct{})}
	s := setup(t, t.TempDir(), p)
	s.upload(t)
	url := s.create(t)
	select {
	case <-p.started:
	case <-s.ctx.Done():
		t.Fatal("not started")
	}
	w := onHeaders{httptest.NewRecorder(), func() { s.send(t, s.request("POST", s.limit, `{"revision":2,"through":1}`), 200) }}
	s.ServeHTTP(w, s.request("GET", url+"/events", ""))
	if s.ctx.Err() != nil || strings.Contains(w.Body.String(), "Teo") {
		t.Fatal(w.Body)
	}
	s.send(t, s.request("GET", url, ""), 404)
	s.send(t, s.request("GET", url+"/events", ""), 404)
	s.send(t, s.request("POST", url+"/stop", ""), 404)
	s.send(t, s.request("POST", s.post, s.body), 409)
}

func TestInterruptedQuestionsAfterRestart(t *testing.T) {
	root := t.TempDir()
	p := &provider{started: make(chan struct{}), release: make(chan struct{})}
	s := setup(t, root, p)
	s.upload(t)
	who := fmt.Sprintf("reader-%x", sha256.Sum256([]byte(s.cookie.Value)))
	var in store.QuestionInput
	if err := json.Unmarshal([]byte(s.body), &in); err != nil {
		t.Fatal(err)
	}
	in.WorkID = strings.Split(s.post, "/")[2]
	queued, _, err := s.db.CreateQuestion(s.ctx, who, "queued", in)
	if err != nil {
		t.Fatal(err)
	}
	running, _, err := s.db.CreateQuestion(s.ctx, who, "once", in)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []store.QuestionDelta{{Revision: 2, Kind: "running"}, {Revision: 3, Kind: "text", Text: "partial"}} {
		if err := s.db.AdvanceQuestion(s.ctx, who, running.ID, d, nil); err != nil {
			t.Fatal(err)
		}
	}
	rates, err := store.NewRates(savant.Model, 1, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.ReserveCharge(s.ctx, store.Billing{Ref: running.ID, Reader: who, Work: in.WorkID}, store.Limits{Public: 1000}, rates, savant.Budget{InputUpperBound: 100, OutputLimit: 50}); err != nil {
		t.Fatal(err)
	}
	s.api.Close()
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}

	next := setup(t, root, p)
	next.cookie, next.post, next.body = s.cookie, s.post, s.body
	for id, rev := range map[string]int64{queued.ID: 2, running.ID: 4} {
		path := "/questions/" + id
		snap := next.get(t, path)
		if snap.State != "failed" || snap.Revision != rev || snap.Answer != "" || len(snap.Citations) != 0 {
			t.Fatal(snap)
		}
		req := next.request("GET", path+"/events", "")
		req.Header.Set("Last-Event-ID", "1")
		w := next.send(t, req, 200)
		if next.ctx.Err() != nil || !strings.Contains(w.Body.String(), "event: failed\n") || strings.Contains(w.Body.String(), "partial") {
			t.Fatal(w.Body)
		}
		next.send(t, next.request("POST", path+"/stop", ""), 204)
	}
	if next.create(t) != "/questions/"+running.ID || p.calls.Load() != 0 {
		t.Fatal("restart replayed an interrupted question")
	}
	held, err := next.db.Charge(next.ctx, running.ID)
	if err != nil || held.Actual != nil || held.Estimate != 200 {
		t.Fatal(held, err)
	}
}
