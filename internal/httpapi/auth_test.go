package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nrynss/sagabreaker/internal/store"
)

// --- fake Resend -----------------------------------------------------

type capturedMail struct {
	From    string   `json:"from"`
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	Text    string   `json:"text"`
	HTML    string   `json:"html"`
	Auth    string   `json:"-"`
}

type fakeResend struct {
	mu    sync.Mutex
	mails []capturedMail
}

func (f *fakeResend) handler(w http.ResponseWriter, r *http.Request) {
	var m capturedMail
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	m.Auth = r.Header.Get("Authorization")
	f.mu.Lock()
	f.mails = append(f.mails, m)
	f.mu.Unlock()
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"id":"email-test"}`))
}

func (f *fakeResend) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.mails)
}

func (f *fakeResend) mail(i int) capturedMail {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mails[i]
}

var codeOfMail = regexp.MustCompile(`code is (\d{6})`)

func (f *fakeResend) code(t *testing.T, i int) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if f.count() > i {
			m := codeOfMail.FindStringSubmatch(f.mail(i).Text)
			if m == nil {
				t.Fatalf("mail %d has no code in text: %q", i, f.mail(i).Text)
			}
			return m[1]
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("mail %d never arrived (have %d)", i, f.count())
	return ""
}

// --- fixture + browser client ----------------------------------------

type authFixture struct {
	db      *store.Store
	mux     *http.ServeMux
	api     *QuestionAPI
	resend  *fakeResend
	browser int
	seq     int
}

func setupAuth(t *testing.T, passcode string, mutate func(*EmailConfig)) *authFixture {
	t.Helper()
	db, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f := &authFixture{db: db, mux: http.NewServeMux(), resend: &fakeResend{}}
	srv := httptest.NewServer(http.HandlerFunc(f.resend.handler))
	t.Cleanup(srv.Close)
	cfg := &EmailConfig{APIKey: "re_test_secret", From: "Sagabreaker <sign-in@send.nryn.dev>", APIBase: srv.URL}
	if mutate != nil {
		mutate(cfg)
	}
	api, err := RegisterReaderWithAuth(f.mux, db, nil, passcode, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(api.Close)
	f.api = api
	return f
}

type authBrowser struct {
	f      *authFixture
	jar    map[string]*http.Cookie
	remote string
}

func (f *authFixture) newBrowser() *authBrowser {
	f.seq++
	return &authBrowser{f: f, jar: map[string]*http.Cookie{},
		remote: fmt.Sprintf("198.51.100.%d:1234", 10+f.seq)}
}

// do performs one request with the browser's cookie jar and folds
// every Set-Cookie back into it (an empty value deletes).
func (b *authBrowser) do(method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = b.remote
	for _, c := range b.jar {
		req.AddCookie(c)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	b.f.mux.ServeHTTP(w, req)
	for _, c := range w.Result().Cookies() {
		if c.Value == "" {
			delete(b.jar, c.Name)
		} else {
			b.jar[c.Name] = c
		}
	}
	return w
}

// clone shares the remote address but copies the jar, optionally
// dropping cookies (e.g. account-only or anonymous-only views).
func (b *authBrowser) clone(drop ...string) *authBrowser {
	out := &authBrowser{f: b.f, jar: map[string]*http.Cookie{}, remote: b.remote}
	for name, c := range b.jar {
		skip := false
		for _, d := range drop {
			if name == d {
				skip = true
			}
		}
		if !skip {
			cp := *c
			out.jar[name] = &cp
		}
	}
	return out
}

const authSource = "Chapter I. One\r\nCafe greeted Lucia.\r\nChapter II. Secret\r\nSENTINEL"

func (b *authBrowser) start(t *testing.T, email string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"email": email})
	w := b.do("POST", "/auth/email/start", string(body), nil)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"ok":true}` {
		t.Fatalf("start(%q): got %d %s", email, w.Code, w.Body.String())
	}
	return w
}

func (b *authBrowser) verify(email, code string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"email": email, "code": code})
	return b.do("POST", "/auth/email/verify", string(body), nil)
}

// signIn runs a full start→verify round-trip, taking the code from
// the captured Resend mail number index (the fixture-wide count
// before the start, so parallel browsers in one test stay exact).
func (b *authBrowser) signIn(t *testing.T, email string) string {
	t.Helper()
	idx := b.f.resend.count()
	b.start(t, email)
	code := b.f.resend.code(t, idx)
	w := b.verify(email, code)
	if w.Code != http.StatusOK {
		t.Fatalf("verify(%q): got %d %s", email, w.Code, w.Body.String())
	}
	return read[map[string]string](t, w)["email"]
}

func (b *authBrowser) session(t *testing.T) sessionResponse {
	t.Helper()
	w := b.do("GET", "/auth/session", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("session: got %d %s", w.Code, w.Body.String())
	}
	return read[sessionResponse](t, w)
}

func wrongCodeFor(code string) string {
	if code != "000000" {
		return "000000"
	}
	return "111111"
}

// TestEmailRoundTripMigrationAndIsolation is the headline flow: an
// anonymous book + provisioned analysis migrate to the account on
// sign-in, the same library is visible from a second browser signed
// in with the same address, a different account sees nothing, sign-out
// revokes the session, and erasure runs under the account owner.
func TestEmailRoundTripMigrationAndIsolation(t *testing.T) {
	f := setupAuth(t, "pw-test", nil)
	a := f.newBrowser()

	bookBody, _ := json.Marshal(map[string]string{"title": "My book", "text": authSource})
	w := a.do("POST", "/works", string(bookBody), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create work: %d %s", w.Code, w.Body.String())
	}
	book := read[index](t, w)
	anonOwner := anonOwnerOf(reqWithCookies(a))
	provPath := fmt.Sprintf("/works/%s/sessions/%s/analyses", book.ID, book.Session)

	// Anonymous provision needs the passcode (unchanged gate).
	w = a.do("POST", provPath, `{"start":false}`, nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("anon provision without passcode: got %d %s", w.Code, w.Body.String())
	}
	w = a.do("POST", provPath, `{"start":false}`, map[string]string{"X-Passcode": "pw-test"})
	if w.Code != http.StatusCreated {
		t.Fatalf("anon provision with passcode: got %d %s", w.Code, w.Body.String())
	}
	anonProvision := read[provisionResponse](t, w)

	// Sign in: mixed-case start, lower-case verify — one canonical
	// account; the display address is stored from the verify
	// request's normalised form (no address is kept with the pending
	// code since migration 0016), while the mail goes to the start's
	// domain-lowered form.
	idx := f.resend.count()
	a.start(t, "Reader@Example.COM")
	code := f.resend.code(t, idx)
	mail := f.resend.mail(idx)
	if mail.Auth != "Bearer re_test_secret" || len(mail.To) != 1 || mail.To[0] != "Reader@example.com" {
		t.Fatalf("unexpected mail envelope: %+v", mail)
	}
	w = a.verify("reader@example.com", code)
	if w.Code != http.StatusOK {
		t.Fatalf("verify: got %d %s", w.Code, w.Body.String())
	}
	if got := read[map[string]string](t, w)["email"]; got != "reader@example.com" {
		t.Fatalf("verify email = %q, want reader@example.com (verify-normalised display)", got)
	}
	accountID := accountIDFor("Reader@example.com")

	// The footprint migrated: works (incl. the media blob), sessions
	// and the provisioned analysis now belong to the account, and
	// the anonymous identity lost them.
	if _, err := f.db.Work(t.Context(), accountID, book.ID); err != nil {
		t.Fatalf("account cannot read migrated work: %v", err)
	}
	if _, err := f.db.Original(t.Context(), accountID, book.ID); err != nil {
		t.Fatalf("account cannot read migrated original: %v", err)
	}
	if _, err := f.db.Work(t.Context(), anonOwner, book.ID); err == nil {
		t.Fatal("anonymous owner still reads migrated work")
	}

	// Session endpoint reports the account, email enabled.
	sess := a.session(t)
	if !sess.EmailEnabled || sess.Account == nil || sess.Account.Email != "reader@example.com" {
		t.Fatalf("session = %+v", sess)
	}

	// Signed-in provision needs no passcode and returns the SAME
	// migrated analysis (created=false).
	w = a.do("POST", provPath, `{"start":false}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("account provision without passcode: got %d %s", w.Code, w.Body.String())
	}
	if got := read[provisionResponse](t, w); got.AnalysisID != anonProvision.AnalysisID || got.Created {
		t.Fatalf("account provision = %+v, want same analysis %s created=false", got, anonProvision.AnalysisID)
	}

	// Account-cookie-only browser: the library follows the account
	// across cookies/devices; the anonymous cookie alone lost it.
	acctOnly := a.clone(ownerCookie)
	if w := acctOnly.do("POST", "/works/"+book.ID+"/open", "", nil); w.Code != http.StatusOK {
		t.Fatalf("account-only open: got %d %s", w.Code, w.Body.String())
	}
	anonOnly := a.clone(accountCookie)
	if w := anonOnly.do("POST", "/works/"+book.ID+"/open", "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("anon-only open after migration: got %d %s", w.Code, w.Body.String())
	}

	// Second browser, same address: same library.
	b2 := f.newBrowser()
	if got := b2.signIn(t, "reader@example.com"); got != "reader@example.com" {
		t.Fatalf("second browser email = %q", got)
	}
	b2Acct := b2.clone(ownerCookie)
	if w := b2Acct.do("POST", "/works/"+book.ID+"/open", "", nil); w.Code != http.StatusOK {
		t.Fatalf("second-browser account open: got %d %s", w.Code, w.Body.String())
	}

	// A different account sees nothing of the private work.
	c := f.newBrowser()
	c.signIn(t, "other@example.com")
	if w := c.clone(ownerCookie).do("POST", "/works/"+book.ID+"/open", "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("foreign account open: got %d %s", w.Code, w.Body.String())
	}

	// Sign-out revokes the presented session immediately.
	savedAccountCookie := *a.jar[accountCookie]
	w = a.do("POST", "/auth/logout", "", nil)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"ok":true}` {
		t.Fatalf("logout: got %d %s", w.Code, w.Body.String())
	}
	if sess := a.session(t); sess.Account != nil {
		t.Fatalf("session after logout = %+v", sess.Account)
	}
	stale := f.newBrowser()
	stale.jar[accountCookie] = &savedAccountCookie
	if w := stale.do("POST", "/works/"+book.ID+"/open", "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("open with signed-out cookie: got %d %s", w.Code, w.Body.String())
	}

	// Erasure under the account owner (same paths as anonymous):
	// the second browser is still signed in as the account.
	w = b2.do("DELETE", "/works/"+book.ID, "", nil)
	if w.Code != http.StatusNoContent {
		t.Fatalf("account delete: got %d %s", w.Code, w.Body.String())
	}
	if w := b2.do("POST", "/works/"+book.ID+"/open", "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("open after account erasure: got %d %s", w.Code, w.Body.String())
	}
}

func reqWithCookies(b *authBrowser) *http.Request {
	req := httptest.NewRequest("GET", "/", nil)
	for _, c := range b.jar {
		req.AddCookie(c)
	}
	return req
}

// TestEmailCodeAttemptsReplaceAndExpiry covers the code lifecycle:
// wrong guesses give one generic refusal, five burn the code,
// a resend replaces the pending code, and expired codes never verify.
func TestEmailCodeAttemptsReplaceAndExpiry(t *testing.T) {
	t.Run("wrong guesses burn after five", func(t *testing.T) {
		f := setupAuth(t, "", nil)
		b := f.newBrowser()
		idx := f.resend.count()
		b.start(t, "burn@example.com")
		code := f.resend.code(t, idx)
		var firstBody string
		for i := 0; i < 5; i++ {
			w := b.verify("burn@example.com", wrongCodeFor(code))
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("wrong attempt %d: got %d %s", i+1, w.Code, w.Body.String())
			}
			if i == 0 {
				firstBody = w.Body.String()
			} else if w.Body.String() != firstBody {
				t.Fatalf("wrong-code refusals differ: %q vs %q", firstBody, w.Body.String())
			}
		}
		if w := b.verify("burn@example.com", code); w.Code != http.StatusUnauthorized {
			t.Fatalf("burned code verified: got %d %s", w.Code, w.Body.String())
		}
		if sess := b.session(t); sess.Account != nil {
			t.Fatal("burned code established a session")
		}
	})

	t.Run("resend replaces the pending code", func(t *testing.T) {
		f := setupAuth(t, "", nil)
		b := f.newBrowser()
		idx := f.resend.count()
		b.start(t, "swap@example.com")
		code1 := f.resend.code(t, idx)
		idx2 := f.resend.count()
		b.start(t, "swap@example.com")
		code2 := f.resend.code(t, idx2)
		if code1 == code2 {
			t.Skip("random codes collided")
		}
		if w := b.verify("swap@example.com", code1); w.Code != http.StatusUnauthorized {
			t.Fatalf("replaced code verified: got %d %s", w.Code, w.Body.String())
		}
		if w := b.verify("swap@example.com", code2); w.Code != http.StatusOK {
			t.Fatalf("replacement code refused: got %d %s", w.Code, w.Body.String())
		}
	})

	t.Run("expired codes never verify", func(t *testing.T) {
		f := setupAuth(t, "", func(c *EmailConfig) { c.CodeTTL = 60 * time.Millisecond })
		b := f.newBrowser()
		idx := f.resend.count()
		b.start(t, "late@example.com")
		code := f.resend.code(t, idx)
		time.Sleep(1100 * time.Millisecond) // TTLs are stored in whole seconds (60ms → 1s)
		if w := b.verify("late@example.com", code); w.Code != http.StatusUnauthorized {
			t.Fatalf("expired code verified: got %d %s", w.Code, w.Body.String())
		}
	})

	t.Run("codes are bound to the flow cookie", func(t *testing.T) {
		f := setupAuth(t, "", nil)
		a := f.newBrowser()
		idx := f.resend.count()
		a.start(t, "flow@example.com")
		code := f.resend.code(t, idx)
		other := f.newBrowser()
		if w := other.verify("flow@example.com", code); w.Code != http.StatusUnauthorized {
			t.Fatalf("foreign flow verified another flow's code: got %d", w.Code)
		}
		// The owning flow still has its attempts (the foreign guess
		// burned only its own, empty, pending slot).
		if w := a.verify("flow@example.com", code); w.Code != http.StatusOK {
			t.Fatalf("owning flow refused after foreign guess: got %d %s", w.Code, w.Body.String())
		}
	})
}

// TestEmailRateLimits covers the per-address and global-day caps:
// suppressed sends still answer the generic 200 and store an
// unmatchable pending code, so no code verifies afterwards.
func TestEmailRateLimits(t *testing.T) {
	t.Run("per-address cap suppresses the fourth send", func(t *testing.T) {
		f := setupAuth(t, "", nil)
		b := f.newBrowser()
		var lastCode string
		for i := 0; i < 3; i++ {
			idx := f.resend.count()
			b.start(t, "cap@example.com")
			lastCode = f.resend.code(t, idx)
		}
		b.start(t, "cap@example.com") // 4th: generic 200, no mail
		f.api.auth.Wait()
		if got := f.resend.count(); got != 3 {
			t.Fatalf("mails after capped start = %d, want 3", got)
		}
		if w := b.verify("cap@example.com", lastCode); w.Code != http.StatusUnauthorized {
			t.Fatalf("code after capped resend verified: got %d %s", w.Code, w.Body.String())
		}
	})

	t.Run("global daily cap suppresses further sends", func(t *testing.T) {
		f := setupAuth(t, "", func(c *EmailConfig) { c.GlobalPerDay = 2 })
		a := f.newBrowser()
		a.signIn(t, "day-a@example.com")
		b := f.newBrowser()
		b.signIn(t, "day-b@example.com")
		if got := f.resend.count(); got != 2 {
			t.Fatalf("mails = %d, want 2", got)
		}
		c := f.newBrowser()
		c.start(t, "day-c@example.com") // over the day cap: generic 200
		f.api.auth.Wait()
		if got := f.resend.count(); got != 2 {
			t.Fatalf("mails after day-capped start = %d, want 2", got)
		}
		if w := c.verify("day-c@example.com", "123456"); w.Code != http.StatusUnauthorized {
			t.Fatalf("day-capped flow verified: got %d", w.Code)
		}
		if sess := c.session(t); sess.Account != nil {
			t.Fatal("day-capped flow established a session")
		}
	})
}

// TestEmailEnumerationResistance: known and unknown addresses are
// indistinguishable at start and at verify; malformed input is the
// only 400.
func TestEmailEnumerationResistance(t *testing.T) {
	f := setupAuth(t, "", nil)
	known := f.newBrowser()
	known.signIn(t, "known@example.com")

	b := f.newBrowser()
	startKnown := b.start(t, "known@example.com").Body.String()
	startUnknown := b.start(t, "unknown@example.com").Body.String()
	if startKnown != startUnknown {
		t.Fatalf("start responses differ: %q vs %q", startKnown, startUnknown)
	}
	// Both wrong-code verifies give the identical generic refusal.
	// (The second start replaced the first's pending code in this
	// flow, so both guesses are simply wrong codes either way.)
	w1 := b.verify("known@example.com", "000000")
	w2 := b.verify("unknown@example.com", "000000")
	if w1.Code != http.StatusUnauthorized || w2.Code != http.StatusUnauthorized || w1.Body.String() != w2.Body.String() {
		t.Fatalf("verify refusals differ: %d %q vs %d %q", w1.Code, w1.Body.String(), w2.Code, w2.Body.String())
	}
	for _, bad := range []string{"not-an-email", "a@b", "@x.com", "a b@x.com", "a@x..com"} {
		body, _ := json.Marshal(map[string]string{"email": bad})
		if w := b.do("POST", "/auth/email/start", string(body), nil); w.Code != http.StatusBadRequest {
			t.Fatalf("start(%q): got %d, want 400", bad, w.Code)
		}
		body, _ = json.Marshal(map[string]string{"email": bad, "code": "123456"})
		if w := b.do("POST", "/auth/email/verify", string(body), nil); w.Code != http.StatusBadRequest {
			t.Fatalf("verify(%q): got %d, want 400", bad, w.Code)
		}
	}
}

// TestEmailDisabledMode: with no Resend key the session endpoint
// reports email_enabled:false, start answers the generic 200 without
// sending (there is no pending usable code), and verify refuses.
func TestEmailDisabledMode(t *testing.T) {
	db, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	mux := http.NewServeMux()
	api, err := RegisterReader(mux, db, nil, "pw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(api.Close)
	f := &authFixture{db: db, mux: mux, api: api, resend: &fakeResend{}}
	b := f.newBrowser()
	sess := b.session(t)
	if sess.EmailEnabled || sess.Account != nil {
		t.Fatalf("disabled session = %+v", sess)
	}
	b.start(t, "anyone@example.com")
	if w := b.verify("anyone@example.com", "123456"); w.Code != http.StatusUnauthorized {
		t.Fatalf("disabled verify: got %d %s", w.Code, w.Body.String())
	}
	// Logout is a harmless generic 200 with no session present.
	if w := b.do("POST", "/auth/logout", "", nil); w.Code != http.StatusOK {
		t.Fatalf("disabled logout: got %d", w.Code)
	}
}

// TestAccountSessionExpiry: a short-lived session resolves, then
// expires — the session endpoint reports signed-out and clears the
// cookie.
func TestAccountSessionExpiry(t *testing.T) {
	f := setupAuth(t, "", func(c *EmailConfig) { c.SessionTTL = 60 * time.Millisecond })
	b := f.newBrowser()
	b.signIn(t, "short@example.com")
	if sess := b.session(t); sess.Account == nil {
		t.Fatal("fresh session did not resolve")
	}
	time.Sleep(1100 * time.Millisecond) // TTLs are stored in whole seconds (60ms → 1s)
	w := b.do("GET", "/auth/session", "", nil)
	sess := read[sessionResponse](t, w)
	if sess.Account != nil {
		t.Fatalf("expired session still resolves: %+v", sess.Account)
	}
	if !strings.Contains(w.Header().Get("Set-Cookie"), accountCookie+"=") {
		t.Fatalf("expired session cookie not cleared: %q", w.Header().Get("Set-Cookie"))
	}
}

// TestEmailConfigFromEnv covers the env contract: disabled with no
// key, defaults, file key (which wins like Keystone), unreadable or
// empty file errors, and sender validation — errors never carry the
// key.
func TestEmailConfigFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	cfg, err := EmailConfigFromEnv(env(nil))
	if err != nil || cfg != nil {
		t.Fatalf("no env: cfg=%v err=%v, want disabled", cfg, err)
	}
	cfg, err = EmailConfigFromEnv(env(map[string]string{"SAGABREAKER_RESEND_API_KEY": " re_live "}))
	if err != nil || cfg == nil || cfg.APIKey != "re_live" ||
		cfg.From != "Sagabreaker <sign-in@send.nryn.dev>" || cfg.APIBase != "https://api.resend.com" {
		t.Fatalf("key env: cfg=%v err=%v", cfg, err)
	}
	if strings.Contains(cfg.String(), "re_live") {
		t.Fatal("config String() leaks the key")
	}

	dir := t.TempDir()
	keyFile := filepath.Join(dir, "resend.key")
	if err := os.WriteFile(keyFile, []byte("re_from_file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = EmailConfigFromEnv(env(map[string]string{
		"SAGABREAKER_RESEND_API_KEY": "re_env", "SAGABREAKER_RESEND_API_KEY_FILE": keyFile,
		"SAGABREAKER_RESEND_API_BASE": "http://127.0.0.1:9999/",
	}))
	if err != nil || cfg == nil || cfg.APIKey != "re_from_file" || cfg.APIBase != "http://127.0.0.1:9999/" {
		t.Fatalf("file env: cfg=%v err=%v", cfg, err)
	}

	_, err = EmailConfigFromEnv(env(map[string]string{
		"SAGABREAKER_RESEND_API_KEY_FILE": filepath.Join(dir, "missing"),
		"SAGABREAKER_RESEND_API_KEY":      "re_env_secret",
	}))
	if err == nil || strings.Contains(err.Error(), "re_env_secret") {
		t.Fatalf("missing key file: err=%v", err)
	}
	emptyFile := filepath.Join(dir, "empty.key")
	if err := os.WriteFile(emptyFile, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := EmailConfigFromEnv(env(map[string]string{"SAGABREAKER_RESEND_API_KEY_FILE": emptyFile})); err == nil {
		t.Fatal("empty key file accepted")
	}
	for _, bad := range []string{
		"Keystone", "Keystone <x@y.dev>\r\nBcc: z@y.dev", "not an address", "Name <bad>", "<x@y.dev",
	} {
		_, err := EmailConfigFromEnv(env(map[string]string{
			"SAGABREAKER_RESEND_API_KEY": "re_env_secret", "SAGABREAKER_EMAIL_FROM": bad,
		}))
		if err == nil || strings.Contains(err.Error(), "re_env_secret") {
			t.Fatalf("from %q: err=%v", bad, err)
		}
	}
	for _, good := range []string{"sign-in@send.nryn.dev", "Sagabreaker <sign-in@send.nryn.dev>"} {
		if _, err := EmailConfigFromEnv(env(map[string]string{
			"SAGABREAKER_RESEND_API_KEY": "re_env", "SAGABREAKER_EMAIL_FROM": good,
		})); err != nil {
			t.Fatalf("from %q rejected: %v", good, err)
		}
	}
	if _, err := EmailConfigFromEnv(env(map[string]string{
		"SAGABREAKER_RESEND_API_KEY": "re_env", "SAGABREAKER_RESEND_API_BASE": "ftp://x",
	})); err == nil {
		t.Fatal("non-http API base accepted")
	}
}

// TestAddressNormalisation mirrors Keystone's address rules.
func TestAddressNormalisation(t *testing.T) {
	got, err := normalizeAddress("  Ann@School.EDU ")
	if err != nil || got != "Ann@school.edu" {
		t.Fatalf("normalize = %q, %v", got, err)
	}
	// NFC: a decomposed é becomes the composed one.
	got, err = normalizeAddress("re\u0301a@x.fr")
	if err != nil || got != "r\u00e9a@x.fr" {
		t.Fatalf("nfc normalize = %q, %v", got, err)
	}
	if accountIDFor(got) != accountIDFor("R\u00c9A@x.fr") {
		t.Fatal("canonical account ids differ by case")
	}
	id := accountIDFor("ann@school.edu")
	if id != accountIDFor("Ann@School.edu") || len(id) != 35 || !strings.HasPrefix(id, "em-") {
		t.Fatalf("account id = %q", id)
	}
	if accountIDFor("ann@school.edu") == accountIDFor("ann+k@school.edu") {
		t.Fatal("+tag folded into the base account")
	}
	for _, bad := range []string{
		"", "ann", "@x.edu", "ann@", "ann@x", "a b@x.edu", "a@b@x.edu", "a@x..edu",
		"a@.x.edu", "a,b@x.edu", "<a@x.edu>", "a@-x.edu", "a@x-.edu", "a@x_y.edu",
		"a@x.edu.", "a\u200bb@x.edu", "a\u202eb@x.edu", "a@bücher.example", "a\n@x.edu",
	} {
		if _, err := normalizeAddress(bad); err == nil {
			t.Fatalf("normalize(%q) accepted", bad)
		}
	}
	if err := checkFrom("Sagabreaker <sign-in@send.nryn.dev>"); err != nil {
		t.Fatal(err)
	}
	if err := checkFrom("sign-in@send.nryn.dev"); err != nil {
		t.Fatal(err)
	}
	if err := checkFrom("Sagabreaker"); err == nil {
		t.Fatal("bare name accepted as sender")
	}
	for i := 0; i < 50; i++ {
		if c := newEmailCode(); len(c) != 6 {
			t.Fatalf("code = %q", c)
		}
	}
}

// --- remediation round 2 (M1, m1, m2, m3, m5) ---

func ipReq(remote string, headers map[string]string) *http.Request {
	req := httptest.NewRequest("POST", "/auth/email/start", nil)
	req.RemoteAddr = remote
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req
}

// TestClientIPKeyTrust mirrors keel gate's clientKey table: headers
// only from a trusted (private/loopback docker) peer, CF first, then
// rightmost XFF; IPv6 collapses to /64.
func TestClientIPKeyTrust(t *testing.T) {
	cases := []struct {
		name    string
		peer    string
		headers map[string]string
		want    string
	}{
		{"untrusted peer ignores headers", "203.0.113.9:4444", map[string]string{"CF-Connecting-IP": "198.51.100.1", "X-Forwarded-For": "198.51.100.2"}, "203.0.113.9"},
		{"trusted peer prefers CF", "172.18.0.4:33000", map[string]string{"CF-Connecting-IP": "198.51.100.1", "X-Forwarded-For": "203.0.113.7"}, "198.51.100.1"},
		{"trusted peer rightmost XFF", "172.18.0.4:33000", map[string]string{"X-Forwarded-For": "1.1.1.1, 203.0.113.7"}, "203.0.113.7"},
		{"trusted peer forged leftmost ignored", "10.0.0.2:1", map[string]string{"X-Forwarded-For": "1.1.1.1, 2.2.2.2, 203.0.113.8"}, "203.0.113.8"},
		{"garbage CF falls to XFF", "172.18.0.4:1", map[string]string{"CF-Connecting-IP": "not-an-ip", "X-Forwarded-For": "203.0.113.8"}, "203.0.113.8"},
		{"trusted peer no headers keys on peer", "127.0.0.1:8080", nil, "127.0.0.1"},
		{"v6 CF collapses to /64", "172.18.0.4:1", map[string]string{"CF-Connecting-IP": "2001:db8:1:2:3:4:5:6"}, "2001:db8:1:2::/64"},
		{"untrusted v6 peer collapses to /64", "[2001:db8:9:9::1]:9000", map[string]string{"CF-Connecting-IP": "198.51.100.5"}, "2001:db8:9:9::/64"},
		{"v4-in-v6 CF unmaps", "172.18.0.4:1", map[string]string{"CF-Connecting-IP": "::ffff:203.0.113.8"}, "203.0.113.8"},
		{"XFF entry with port", "10.0.0.2:1", map[string]string{"X-Forwarded-For": "203.0.113.8:19000"}, "203.0.113.8"},
		{"unparseable peer shared bucket", "@", nil, "peer:@"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := clientIPKey(ipReq(tc.peer, tc.headers)); got != tc.want {
				t.Fatalf("clientIPKey = %q, want %q", got, tc.want)
			}
		})
	}
	// Same /64, different hosts: one bucket. Different /64: distinct.
	a := clientIPKey(ipReq("172.18.0.4:1", map[string]string{"CF-Connecting-IP": "2001:db8:1:2::1"}))
	b := clientIPKey(ipReq("172.18.0.4:1", map[string]string{"CF-Connecting-IP": "2001:db8:1:2:ffff:ffff:ffff:ffff"}))
	c := clientIPKey(ipReq("172.18.0.4:1", map[string]string{"CF-Connecting-IP": "2001:db8:1:3::1"}))
	if a != b || a == c {
		t.Fatalf("/64 collapse wrong: %q %q %q", a, b, c)
	}
}

func (b *authBrowser) startH(t *testing.T, email string, headers map[string]string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"email": email})
	w := b.do("POST", "/auth/email/start", string(body), headers)
	if w.Code != http.StatusOK {
		t.Fatalf("start(%q): got %d %s", email, w.Code, w.Body.String())
	}
}

func waitMails(t *testing.T, f *fakeResend, n int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if f.count() >= n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("wanted %d mails, have %d", n, f.count())
}

// TestStartLimiterPerIPNotGlobal (M1): behind one trusted docker peer
// (Traefik), distinct CF identities get distinct start buckets — one
// busy identity cannot exhaust everyone else's sign-in budget.
func TestStartLimiterPerIPNotGlobal(t *testing.T) {
	f := setupAuth(t, "", nil)
	a := f.newBrowser()
	a.remote = "172.18.0.4:9999" // the single Traefik docker peer
	hdrA := map[string]string{"CF-Connecting-IP": "198.51.100.10"}
	for i := 0; i < 20; i++ {
		a.startH(t, fmt.Sprintf("u%d@example.com", i), hdrA)
	}
	waitMails(t, f.resend, 20)
	// 21st start from identity A: suppressed (generic 200, no mail).
	a.startH(t, "u20@example.com", hdrA)
	f.api.auth.Wait()
	if got := f.resend.count(); got != 20 {
		t.Fatalf("mails after capped identity start = %d, want 20", got)
	}
	// Identity B behind the same peer still gets mail.
	b := f.newBrowser()
	b.remote = "172.18.0.4:9999"
	b.startH(t, "fresh@example.com", map[string]string{"CF-Connecting-IP": "198.51.100.11"})
	waitMails(t, f.resend, 21)
}

// TestVerifyLimiterGenericAndWindow (m1): bursts of verify attempts
// past the per-IP cap get the identical generic 401 without burning
// the pending code; after the window (fake clock) the code verifies.
func TestVerifyLimiterGenericAndWindow(t *testing.T) {
	var mu sync.Mutex
	cur := time.Unix(1_700_000_000, 0)
	f := setupAuth(t, "", func(c *EmailConfig) {
		c.VerifyPerIP = 3
		c.CodeTTL = 2 * time.Hour // outlives the limiter window advance below
		c.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return cur }
	})
	b := f.newBrowser()
	idx := f.resend.count()
	b.start(t, "throttle@example.com")
	code := f.resend.code(t, idx)
	var firstBody string
	for i := 0; i < 3; i++ {
		w := b.verify("throttle@example.com", wrongCodeFor(code))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: got %d", i+1, w.Code)
		}
		if i == 0 {
			firstBody = w.Body.String()
		}
	}
	// Over the cap: even the CORRECT code gets the identical generic
	// 401, and the store attempt budget is untouched (3 wrongs banked,
	// 2 left — the correct code below still succeeds afterwards).
	w := b.verify("throttle@example.com", code)
	if w.Code != http.StatusUnauthorized || w.Body.String() != firstBody {
		t.Fatalf("capped correct attempt: got %d %q", w.Code, w.Body.String())
	}
	mu.Lock()
	cur = cur.Add(61 * time.Minute)
	mu.Unlock()
	if w := b.verify("throttle@example.com", code); w.Code != http.StatusOK {
		t.Fatalf("after window: got %d %s", w.Code, w.Body.String())
	}
}

// TestHostCookiesAndLegacyFallback (m2): __Host- cookies are set
// Secure+Path=/; legacy names still read for continuity and rotate.
func TestHostCookiesAndLegacyFallback(t *testing.T) {
	f := setupAuth(t, "", nil)
	b := f.newBrowser()
	body, _ := json.Marshal(map[string]string{"title": "Legacy tale", "text": authSource})
	w := b.do("POST", "/works", string(body), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	book := read[index](t, w)
	setCookies := strings.Join(w.Header().Values("Set-Cookie"), "\n")
	if !strings.Contains(setCookies, ownerCookie+"=") || !strings.Contains(setCookies, "Secure") || !strings.Contains(setCookies, "Path=/") {
		t.Fatalf("anon cookie not __Host-/Secure/Path=/: %q", setCookies)
	}
	if _, ok := b.jar[ownerCookie]; !ok {
		t.Fatalf("jar missing %s: %v", ownerCookie, b.jar)
	}

	// Legacy continuity: a browser holding ONLY the legacy anon name
	// keeps its owner; the response rotates it to the prefixed name
	// (same value) and clears the legacy name.
	legacyToken := b.jar[ownerCookie].Value
	legacy := &authBrowser{f: f, jar: map[string]*http.Cookie{
		legacyOwnerCookie: {Name: legacyOwnerCookie, Value: legacyToken},
	}, remote: b.remote}
	w = legacy.do("POST", "/works/"+book.ID+"/open", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("legacy-cookie open: got %d %s", w.Code, w.Body.String())
	}
	setCookies = strings.Join(w.Header().Values("Set-Cookie"), "\n")
	if !strings.Contains(setCookies, ownerCookie+"="+legacyToken) {
		t.Fatalf("legacy value not rotated to prefixed name: %q", setCookies)
	}
	if _, ok := legacy.jar[ownerCookie]; !ok {
		t.Fatal("rotated prefixed cookie not stored")
	}
	if _, ok := legacy.jar[legacyOwnerCookie]; ok {
		t.Fatal("legacy cookie not cleared on rotation")
	}

	// Account cookie: set prefixed+Secure on verify; a legacy-named
	// presenting cookie still resolves the session; logout clears both.
	idx := f.resend.count()
	b.start(t, "host@example.com")
	code := f.resend.code(t, idx)
	w = b.verify("host@example.com", code)
	if w.Code != http.StatusOK {
		t.Fatalf("verify: got %d %s", w.Code, w.Body.String())
	}
	setCookies = strings.Join(w.Header().Values("Set-Cookie"), "\n")
	if !strings.Contains(setCookies, accountCookie+"=") || !strings.Contains(setCookies, "Secure") {
		t.Fatalf("account cookie not __Host-/Secure: %q", setCookies)
	}
	acctToken := b.jar[accountCookie].Value
	legacyAcct := &authBrowser{f: f, jar: map[string]*http.Cookie{
		legacyAccountCookie: {Name: legacyAccountCookie, Value: acctToken},
	}, remote: b.remote}
	if sess := legacyAcct.session(t); sess.Account == nil {
		t.Fatal("legacy-named account cookie did not resolve")
	}
	w = legacyAcct.do("POST", "/auth/logout", "", nil)
	setCookies = strings.Join(w.Header().Values("Set-Cookie"), "\n")
	if !strings.Contains(setCookies, accountCookie+"=") || !strings.Contains(setCookies, legacyAccountCookie+"=") {
		t.Fatalf("logout did not clear both names: %q", setCookies)
	}
	if sess := legacyAcct.session(t); sess.Account != nil {
		t.Fatal("session still resolves after logout via legacy name")
	}
}

// TestExpiredCodesSweptOnStart (m3): a start deletes expired pending
// codes (including other flows'), and verify still works from the
// request's own address.
func TestExpiredCodesSweptOnStart(t *testing.T) {
	f := setupAuth(t, "", nil)
	if _, err := f.db.DB().Writer().ExecContext(t.Context(),
		`INSERT INTO email_codes(pending_key,account_id,code_hash,attempts,expires_at,created_at) VALUES('stale-key','em-x','h',0,1,1)`); err != nil {
		t.Fatal(err)
	}
	b := f.newBrowser()
	b.signIn(t, "sweep@example.com") // its start sweeps first
	var n int
	if err := f.db.DB().Reader().QueryRowContext(t.Context(),
		`SELECT count(*) FROM email_codes WHERE pending_key='stale-key'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("expired code not swept on start")
	}
}

// TestFakeClockOwnerFallback (m5): session expiry on the owner path
// is judged by the AuthService clock — advancing it past the session
// TTL drops the browser back to anonymous ownership.
func TestFakeClockOwnerFallback(t *testing.T) {
	var mu sync.Mutex
	cur := time.Unix(1_700_000_000, 0)
	f := setupAuth(t, "", func(c *EmailConfig) {
		c.SessionTTL = time.Hour
		c.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return cur }
	})
	b := f.newBrowser()
	body, _ := json.Marshal(map[string]string{"title": "Clock tale", "text": authSource})
	w := b.do("POST", "/works", string(body), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	book := read[index](t, w)
	b.signIn(t, "clock@example.com")
	acctOnly := b.clone(ownerCookie)
	if w := acctOnly.do("POST", "/works/"+book.ID+"/open", "", nil); w.Code != http.StatusOK {
		t.Fatalf("open at T0: got %d %s", w.Code, w.Body.String())
	}
	mu.Lock()
	cur = cur.Add(2 * time.Hour)
	mu.Unlock()
	if w := acctOnly.do("POST", "/works/"+book.ID+"/open", "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("open after fake-clock session expiry: got %d %s, want anonymous 404", w.Code, w.Body.String())
	}
}
