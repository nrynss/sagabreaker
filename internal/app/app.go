// Package app configures and serves the local reader.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nrynss/keel/wire"
)

type Settings struct {
	Addr, DataDir string
	Fixture       bool
	apiKey        string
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
	if !s.Fixture {
		s.apiKey = strings.TrimSpace(getenv("SUBQ_API_KEY"))
	}
	return s, nil
}

type Service struct {
	server   *http.Server
	draining atomic.Bool
}

func New(s Settings) (*Service, error) {
	if strings.TrimSpace(s.DataDir) == "" {
		return nil, errors.New("data directory is required")
	}
	if err := os.MkdirAll(s.DataDir, 0700); err != nil {
		return nil, err
	}
	provider := "disabled"
	if s.Fixture {
		provider = "fixture"
	} else if s.apiKey != "" {
		provider = "configured"
	}
	mux := http.NewServeMux()
	svc := &Service{server: &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute}}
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
