package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/internal/store"
)

// setupPublish builds the auth fixture with an operator allowlist
// (no passcode: account sessions satisfy the gate, and publish must
// work for account sessions alone).
func setupPublish(t *testing.T, rawOperators string) *authFixture {
	t.Helper()
	operators, err := ParseOperatorEmails(rawOperators)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f := &authFixture{db: db, mux: http.NewServeMux(), resend: &fakeResend{}}
	srv := httptest.NewServer(http.HandlerFunc(f.resend.handler))
	t.Cleanup(srv.Close)
	cfg := &EmailConfig{APIKey: "re_test_secret", From: "Sagabreaker <sign-in@send.nryn.dev>", APIBase: srv.URL}
	api, err := RegisterReaderWithAuthAndOperators(f.mux, db, nil, "", cfg, operators)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(api.Close)
	f.api = api
	return f
}

func (b *authBrowser) upload(t *testing.T, title string) index {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"title": title, "text": authSource})
	w := b.do("POST", "/works", string(body), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("upload: got %d %s", w.Code, w.Body.String())
	}
	return read[index](t, w)
}

func (b *authBrowser) publish(t *testing.T, workID string) *httptest.ResponseRecorder {
	t.Helper()
	return b.do("POST", "/works/"+workID+"/publish", "", nil)
}

func TestParseOperatorEmailsCanonicalizes(t *testing.T) {
	got, err := ParseOperatorEmails("  OP@Example.COM ,Second@X.Dev, op@example.com,")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got["op@example.com"] || !got["second@x.dev"] {
		t.Fatalf("operators = %v", got)
	}
	for _, empty := range []string{"", "  ", ", ,"} {
		got, err := ParseOperatorEmails(empty)
		if err != nil || len(got) != 0 {
			t.Fatalf("empty %q: got=%v err=%v", empty, got, err)
		}
	}
	if _, err := ParseOperatorEmails("not-an-email"); err == nil {
		t.Fatal("malformed entry accepted")
	}
	if _, err := ParseOperatorEmails("ok@x.dev, bad@@x.dev"); err == nil {
		t.Fatal("malformed second entry accepted")
	}
}

// TestOperatorPublishFlow (T9.2): a signed-in operator publishes
// their own upload idempotently; another (anonymous) visitor can
// then open it and provisions their OWN analysis; every refusal —
// non-operator, foreign work, anonymous caller, missing work — is
// the identical shared 404 body.
func TestOperatorPublishFlow(t *testing.T) {
	f := setupPublish(t, "Operator@Example.com")
	op := f.newBrowser()
	// Anonymous upload first, then sign in: migration must move the
	// work to the account before it can be published.
	book := op.upload(t, "Operator book")
	op.signIn(t, "operator@example.com")
	if sess := op.session(t); sess.Account == nil || !sess.Account.Operator || !sess.Operator ||
		sess.Account.Email != "operator@example.com" {
		t.Fatalf("operator session = %+v", sess)
	}

	// Missing-work refusal body, captured for indistinguishability.
	missing := op.publish(t, strings.Repeat("a", 32))
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing publish: got %d %s", missing.Code, missing.Body.String())
	}

	w := op.publish(t, book.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("publish: got %d %s", w.Code, w.Body.String())
	}
	receipt := read[publishResponse](t, w)
	if !receipt.Public || receipt.Already || receipt.WorkID != book.ID {
		t.Fatalf("receipt = %+v", receipt)
	}
	w = op.publish(t, book.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("re-publish: got %d %s", w.Code, w.Body.String())
	}
	if receipt := read[publishResponse](t, w); !receipt.Public || !receipt.Already {
		t.Fatalf("re-publish receipt = %+v, want already=true", receipt)
	}

	// A fresh anonymous visitor opens the now-public work and
	// provisions their own analysis (created=true, its own id) —
	// publishing did not share the operator's analysis.
	visitor := f.newBrowser()
	w = visitor.do("POST", "/works/"+book.ID+"/open", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("visitor open: got %d %s", w.Code, w.Body.String())
	}
	opened := read[index](t, w)
	provPath := fmt.Sprintf("/works/%s/sessions/%s/analyses", book.ID, opened.Session)
	w = visitor.do("POST", provPath, `{"start":false}`, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("visitor provision: got %d %s", w.Code, w.Body.String())
	}
	if prov := read[provisionResponse](t, w); !prov.Created {
		t.Fatalf("visitor provision = %+v, want a fresh analysis", prov)
	}

	// Non-operator account: signed in, own work, publish refused
	// with the identical 404 body as a missing work.
	other := f.newBrowser()
	other.signIn(t, "other@example.com")
	if sess := other.session(t); sess.Account == nil || sess.Account.Operator || sess.Operator {
		t.Fatalf("non-operator session = %+v", sess)
	}
	otherBook := other.upload(t, "Other book")
	w = other.publish(t, otherBook.ID)
	if w.Code != http.StatusNotFound || w.Body.String() != missing.Body.String() {
		t.Fatalf("non-operator publish: got %d %s", w.Code, w.Body.String())
	}
	// Operator publishing a foreign work: same refusal.
	w = op.publish(t, otherBook.ID)
	if w.Code != http.StatusNotFound || w.Body.String() != missing.Body.String() {
		t.Fatalf("foreign publish: got %d %s", w.Code, w.Body.String())
	}

	// Anonymous caller (no account session at all) publishing their
	// own anonymous upload: never an operator, same 404.
	anon := f.newBrowser()
	anonBook := anon.upload(t, "Anon book")
	w = anon.publish(t, anonBook.ID)
	if w.Code != http.StatusNotFound || w.Body.String() != missing.Body.String() {
		t.Fatalf("anon publish: got %d %s", w.Code, w.Body.String())
	}
	if sess := anon.session(t); sess.Account != nil || sess.Operator {
		t.Fatalf("anon session = %+v", sess)
	}
}

// TestOperatorPublishRefusesErasingAndEmptyAllowlist (T9.2): an
// erasing work cannot be published, and with no allowlist configured
// even a signed-in account is refused — while the work stays private.
func TestOperatorPublishRefusesErasingAndEmptyAllowlist(t *testing.T) {
	f := setupPublish(t, "operator@example.com")
	op := f.newBrowser()
	op.signIn(t, "operator@example.com")
	book := op.upload(t, "Doomed book")
	accountID := accountIDFor("operator@example.com")
	if _, err := f.db.BeginErase(t.Context(), accountID, book.ID); err != nil {
		t.Fatal(err)
	}
	if w := op.publish(t, book.ID); w.Code != http.StatusNotFound {
		t.Fatalf("publish erasing work: got %d %s", w.Code, w.Body.String())
	}

	f2 := setupPublish(t, "")
	solo := f2.newBrowser()
	solo.signIn(t, "operator@example.com")
	book2 := solo.upload(t, "Nobody publishes")
	if sess := solo.session(t); sess.Operator || sess.Account == nil || sess.Account.Operator {
		t.Fatalf("empty-allowlist session = %+v", sess)
	}
	if w := solo.publish(t, book2.ID); w.Code != http.StatusNotFound {
		t.Fatalf("publish with empty allowlist: got %d %s", w.Code, w.Body.String())
	}
	if got, err := f2.db.Work(t.Context(), accountIDFor("operator@example.com"), book2.ID); err != nil || got.Public {
		t.Fatalf("work after refused publish: %+v err=%v", got, err)
	}
}

// TestPublishedWorkEraseKeepsEditionForOthers (T9.2): after an
// operator publishes, their DELETE erases only their footprint —
// another visitor can still open the edition afterwards.
func TestPublishedWorkEraseKeepsEditionForOthers(t *testing.T) {
	f := setupPublish(t, "operator@example.com")
	op := f.newBrowser()
	op.signIn(t, "operator@example.com")
	book := op.upload(t, "Shared book")
	if w := op.publish(t, book.ID); w.Code != http.StatusOK {
		t.Fatalf("publish: got %d %s", w.Code, w.Body.String())
	}
	visitor := f.newBrowser()
	if w := visitor.do("POST", "/works/"+book.ID+"/open", "", nil); w.Code != http.StatusOK {
		t.Fatalf("visitor open before erase: got %d %s", w.Code, w.Body.String())
	}
	if w := op.do("DELETE", "/works/"+book.ID, "", nil); w.Code != http.StatusNoContent {
		t.Fatalf("publisher delete: got %d %s", w.Code, w.Body.String())
	}
	w := visitor.do("POST", "/works/"+book.ID+"/open", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("visitor open after publisher erase: got %d %s", w.Code, w.Body.String())
	}
	if got, err := f.db.Work(t.Context(), "anyone", book.ID); err != nil || !got.Public {
		t.Fatalf("edition after publisher erase: %+v err=%v", got, err)
	}
}
