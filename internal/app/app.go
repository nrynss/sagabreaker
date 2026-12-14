// Package app configures and serves the local reader.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/nrynss/keel/wire"
	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/httpapi"
	"github.com/nrynss/sagabreaker/internal/store"
)

type Settings struct {
	Addr, DataDir    string
	Fixture          bool
	apiKey, passcode string
	rates            store.Rates
	// split decides when a long text is read in several calls.
	split analysis.SplitPolicy
	email *httpapi.EmailConfig
	// operators is the canonical-email publish allowlist (T9.2);
	// empty means nobody can publish.
	operators map[string]bool
}

func LoadSettings(getenv func(string) string) (Settings, error) {
	s := Settings{Addr: getenv("SAGABREAKER_ADDR"), DataDir: getenv("SAGABREAKER_DATA_DIR")}
	if s.Addr == "" {
		s.Addr = "127.0.0.1:8080"
	}
	if s.DataDir == "" {
		s.DataDir = "data"
	}
	if raw := getenv("SAGABREAKER_FIXTURE"); raw != "" {
		enabled, err := strconv.ParseBool(raw)
		if err != nil {
			return Settings{}, errors.New("SAGABREAKER_FIXTURE must be a boolean")
		}
		s.Fixture = enabled
	}
	if err := s.questions(getenv); err != nil {
		return Settings{}, err
	}
	// Email sign-in (T9.1) is independent of the paid provider: it
	// loads in fixture mode too whenever a Resend key is configured,
	// and stays disabled (nil) with no key. See
	// httpapi.EmailConfigFromEnv for the env contract.
	email, err := httpapi.EmailConfigFromEnv(getenv)
	if err != nil {
		return Settings{}, err
	}
	s.email = email
	// Operator publish allowlist (T9.2): comma-separated canonical
	// emails; empty/unset means nobody is an operator. A malformed
	// entry fails startup (see httpapi.ParseOperatorEmails).
	operators, err := httpapi.ParseOperatorEmails(getenv("SAGABREAKER_OPERATOR_EMAILS"))
	if err != nil {
		return Settings{}, err
	}
	s.operators = operators
	return s, nil
}

type Service struct {
	storage   *store.Store
	questions *httpapi.QuestionAPI
	server    *http.Server
	draining  atomic.Bool
}

// New prepares storage and routes. Call Close even if serving never starts.
func New(s Settings) (*Service, error) {
	storage, err := openStorage(s)
	if err != nil {
		return nil, err
	}
	// Re-index public works stored before their layout was understood, so
	// the shelf count is right before the first request. Only the few works
	// still holding one uncertain chapter are parsed; failure is not fatal.
	upCtx, upCancel := context.WithTimeout(context.Background(), time.Minute)
	if n, kept, err := storage.UpgradeFallbackIndexes(upCtx); err != nil {
		log.Printf("re-index public works: %v", err)
	} else if n > 0 || len(kept) > 0 {
		log.Printf("re-indexed %d public works; kept as they were (they hold derived data): %v", n, kept)
	}
	upCancel()
	provider := "disabled"
	if s.Fixture {
		provider = "fixture"
	} else if s.apiKey != "" {
		provider = "configured"
	}
	mux := http.NewServeMux()
	admission, err := s.admission(storage)
	if err != nil {
		return nil, errors.Join(err, storage.Close())
	}
	questions, err := httpapi.RegisterReaderWithAuthAndOperators(mux, storage, admission, s.passcode, s.email, s.operators)
	if err != nil {
		return nil, errors.Join(err, storage.Close())
	}
	svc := &Service{storage: storage, questions: questions, server: &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute}}
	health := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path == "/readyz" && svc.draining.Load() {
			_ = wire.WriteError(w, http.StatusServiceUnavailable, "draining", "Server is shutting down", nil)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "provider": provider})
	}
	mux.HandleFunc("GET /healthz", health)
	mux.HandleFunc("GET /readyz", health)
	if err := registerStatic(mux); err != nil {
		return nil, errors.Join(err, storage.Close())
	}
	return svc, nil
}

// Serve owns ln and waits for active requests to drain on cancellation.
func (s *Service) Serve(ctx context.Context, ln net.Listener) error {
	done := make(chan error, 1)
	go func() { done <- s.server.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		s.draining.Store(true)
		s.questions.Close()
		timeout, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.server.Shutdown(timeout); err != nil {
			_ = s.server.Close()
			return err
		}
		err := <-done
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
