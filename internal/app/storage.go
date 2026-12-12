package app

import (
	"context"

	"github.com/nrynss/sagabreaker/internal/store"
)

func openStorage(s Settings) (*store.Store, error) {
	return store.Open(context.Background(), s.DataDir)
}

// Close releases the database after Serve drains, or if listening fails.
func (s *Service) Close() error { s.questions.Close(); return s.storage.Close() }
