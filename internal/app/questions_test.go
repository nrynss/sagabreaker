package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

func TestQuestionOptIn(t *testing.T) {
	env := map[string]string{"SAGABREAKER_DATA_DIR": t.TempDir(), "SUBQ_API_KEY": "secret"}
	load := func() (Settings, error) { return LoadSettings(func(k string) string { return env[k] }) }
	settings, err := load()
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(settings)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	w := httptest.NewRecorder()
	svc.server.Handler.ServeHTTP(w, httptest.NewRequest("POST", "/works/sample/questions", nil))
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
	env["SAGABREAKER_RATES_NANOS"] = "free"
	if settings, err := load(); err != nil || settings.rates != (store.Rates{}) {
		t.Fatal("free enabled without opt-in")
	}
	env["SAGABREAKER_LIVE_QUESTIONS"] = "true"
	if _, err := load(); err == nil {
		t.Fatal("missing passcode")
	}
	env["SAGABREAKER_PASSCODE"] = "private"
	expected, err := store.NewFreeRates(savant.Model)
	if err != nil {
		t.Fatal(err)
	}
	if settings, err := load(); err != nil || settings.rates != expected {
		t.Fatal("explicit free rates not configured", err)
	}
	env["SUBQ_API_KEY"] = ""
	if _, err := load(); err == nil {
		t.Fatal("free enabled without API key")
	}
	env["SUBQ_API_KEY"] = "secret"
	for _, rates := range []string{"", "1,2", "0,0,0", "invalid,0,1"} {
		env["SAGABREAKER_RATES_NANOS"] = rates
		if _, err := load(); err == nil {
			t.Fatal("invalid live pricing accepted")
		}
	}
	env["SAGABREAKER_RATES_NANOS"] = "10,2,30"
	if _, err := load(); err != nil {
		t.Fatal(err)
	}
}

// Admission must run above Slots=1 in every mode so the priority gate
// reserves one slot for interactive work, with room for three parts; at Slots=1 a blocked
// background extraction starves questions (T8.2 remediation).
func TestAdmissionSlotsReserveInteractive(t *testing.T) {
	if admissionSlots != 4 {
		t.Fatalf("admissionSlots = %d, want 4 (three background + one reserved interactive)", admissionSlots)
	}
}

func TestQuestionFixture(t *testing.T) {
	env := map[string]string{"SAGABREAKER_DATA_DIR": t.TempDir(), "SAGABREAKER_FIXTURE": "true", "SUBQ_API_KEY": "secret", "SAGABREAKER_LIVE_QUESTIONS": "true"}
	settings, err := LoadSettings(func(k string) string { return env[k] })
	if err != nil || settings.apiKey != "" {
		t.Fatal("fixture configuration")
	}
	svc, err := New(settings)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	var cookie *http.Cookie
	request := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Idempotency-Key", "fixture")
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		svc.server.Handler.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatal(w.Code, w.Body)
		}
		return w
	}
	w := request("POST", "/works", `{"title":"Book","text":"Chapter 1. A letter\nTeo is in Reykjavík."}`, 201)
	cookie = w.Result().Cookies()[0]
	var book struct{ ID, Session string }
	if err := json.Unmarshal(w.Body.Bytes(), &book); err != nil {
		t.Fatal(err)
	}
	w = request("POST", "/works/"+book.ID+"/questions", fmt.Sprintf(`{"question":"Where is Teo?","session_id":%q,"scope_revision":1}`, book.Session), 202)
	path := w.Header().Get("Location")
	deadline := time.Now().Add(5 * time.Second)
	for {
		var q store.Question
		if err := json.Unmarshal(request("GET", path, "", 200).Body.Bytes(), &q); err != nil {
			t.Fatal(err)
		}
		if q.State == "complete" && q.Answer == "Teo is in Reykjavík" {
			return
		}
		if time.Now().After(deadline) || q.State == "failed" {
			t.Fatal(q)
		}
		time.Sleep(time.Millisecond)
	}
}
