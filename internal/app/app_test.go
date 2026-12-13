package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProbes(t *testing.T) {
	for _, tc := range []struct{ key, fixture, want string }{
		{"", "", "disabled"}, {"fake-secret", "", "configured"}, {"fake-secret", "true", "fixture"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "new")
			env := map[string]string{"SAGABREAKER_DATA_DIR": dir, "SUBQ_API_KEY": tc.key, "SAGABREAKER_FIXTURE": tc.fixture}
			s, err := LoadSettings(func(k string) string { return env[k] })
			if err != nil {
				t.Fatal(err)
			}
			if s.Fixture && s.apiKey != "" {
				t.Fatal("fixture retained credential")
			}
			svc, err := New(s)
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			if info, err := os.Stat(dir); err != nil || !info.IsDir() {
				t.Fatal("missing data directory")
			}
			for _, path := range []string{"/healthz", "/readyz"} {
				w := httptest.NewRecorder()
				svc.server.Handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
				if w.Code != 200 || strings.Contains(w.Body.String()+fmt.Sprint(w.Header()), "fake-secret") || !strings.Contains(w.Body.String(), `"provider":"`+tc.want+`"`) {
					t.Fatalf("%s: unexpected probe response", path)
				}
			}
		})
	}
}

func TestInvalidSettings(t *testing.T) {
	_, err := LoadSettings(func(string) string { return "fake-secret" })
	if err == nil || strings.Contains(err.Error(), "fake-secret") {
		t.Fatal("expected redacted configuration error")
	}
	for _, dir := range []string{" ", "app_test.go"} {
		if _, err := New(Settings{DataDir: dir}); err == nil {
			t.Error("accepted invalid directory")
		}
	}
}

func TestShutdown(t *testing.T) {
	svc, err := New(Settings{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	draining := make(chan struct{})
	svc.server.RegisterOnShutdown(func() { close(draining) })
	started := make(chan struct{})
	release := make(chan struct{})
	probes := svc.server.Handler
	svc.server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		probes.ServeHTTP(w, r)
	})
	done := make(chan error, 1)
	go func() { done <- svc.Serve(ctx, ln) }()
	result := make(chan error, 1)
	go func() {
		client := http.Client{Timeout: 4 * time.Second}
		resp, err := client.Get("http://" + ln.Addr().String() + "/healthz")
		if err == nil {
			defer resp.Body.Close()
			_, err = io.ReadAll(resp.Body)
			if resp.StatusCode != 200 {
				t.Errorf("health returned %d", resp.StatusCode)
			}
		}
		result <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("request never started")
	}
	cancel()
	select {
	case <-draining:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown never started")
	}
	w := httptest.NewRecorder()
	probes.ServeHTTP(w, httptest.NewRequest("GET", "/readyz", nil))
	if w.Code != 503 {
		t.Errorf("readiness during shutdown = %d", w.Code)
	}
	select {
	case <-done:
		t.Fatal("server exited before request completed")
	default:
	}
	close(release)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestStorageLifecycle(t *testing.T) {
	settings := Settings{DataDir: t.TempDir()}
	svc, err := New(settings)
	if err != nil {
		t.Fatal(err)
	}
	work, err := svc.storage.CreateWork(t.Context(), "alice", "test", []byte("book"))
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.storage.Work(t.Context(), "alice", work.ID); err == nil {
		t.Fatal("database still open")
	}
	reopened, err := New(settings)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if w, err := reopened.storage.Work(t.Context(), "alice", work.ID); err != nil || w != work {
		t.Fatalf("reopen: %v %v", w, err)
	}
}

func TestEmailSettings(t *testing.T) {
	// No key: email sign-in disabled, session reports false.
	env := map[string]string{"SAGABREAKER_DATA_DIR": t.TempDir()}
	s, err := LoadSettings(func(k string) string { return env[k] })
	if err != nil || s.email != nil {
		t.Fatalf("no key: s.email=%v err=%v", s.email, err)
	}
	svc, err := New(s)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	svc.server.Handler.ServeHTTP(w, httptest.NewRequest("GET", "/auth/session", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"email_enabled":false`) {
		t.Fatalf("disabled session: %d %s", w.Code, w.Body.String())
	}
	svc.Close()

	// A key enables it (from/base default), location never printed.
	env["SAGABREAKER_RESEND_API_KEY"] = "re_secret_test"
	s, err = LoadSettings(func(k string) string { return env[k] })
	if err != nil || s.email == nil || s.email.From != "Sagabreaker <sign-in@send.nryn.dev>" ||
		s.email.APIBase != "https://api.resend.com" {
		t.Fatalf("with key: %+v err=%v", s.email, err)
	}
	svc, err = New(s)
	if err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	svc.server.Handler.ServeHTTP(w, httptest.NewRequest("GET", "/auth/session", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"email_enabled":true`) ||
		strings.Contains(w.Body.String(), "re_secret_test") {
		t.Fatalf("enabled session: %d %s", w.Code, w.Body.String())
	}
	svc.Close()

	// An invalid sender is a startup error that never carries the key.
	env["SAGABREAKER_EMAIL_FROM"] = "Bad\r\nBcc: x@y.dev"
	if _, err := LoadSettings(func(k string) string { return env[k] }); err == nil ||
		strings.Contains(err.Error(), "re_secret_test") {
		t.Fatalf("invalid from: err=%v", err)
	}
	// An unreadable key file fails startup (file wins over env key).
	env["SAGABREAKER_EMAIL_FROM"] = ""
	env["SAGABREAKER_RESEND_API_KEY_FILE"] = filepath.Join(t.TempDir(), "missing.key")
	if _, err := LoadSettings(func(k string) string { return env[k] }); err == nil ||
		strings.Contains(err.Error(), "re_secret_test") {
		t.Fatalf("missing key file: err=%v", err)
	}
}

func TestBrokenDatabaseStopsStartup(t *testing.T) {
	dir := t.TempDir()
	private := filepath.Join(dir, "sagabreaker")
	if err := os.Mkdir(private, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(private, "sagabreaker.db"), []byte("damaged database"), 0600); err != nil {
		t.Fatal(err)
	}
	if svc, err := New(Settings{DataDir: dir}); err == nil {
		svc.Close()
		t.Fatal("started without usable persistence")
	}
}
