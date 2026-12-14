package app

import (
	"errors"
	"strconv"
	"strings"

	"github.com/nrynss/keel/cost"
	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

// A credential by itself must never enable paid submissions. Fixture mode
// ignores live settings and never constructs a network transport.
func (s *Settings) questions(getenv func(string) string) error {
	if s.Fixture {
		return nil
	}
	s.apiKey = strings.TrimSpace(getenv("SUBQ_API_KEY"))
	for name, at := range map[string]*int{
		"SAGABREAKER_CALL_TOKENS": &s.split.CallTokens,
		"SAGABREAKER_PART_TOKENS": &s.split.PartTokens,
	} {
		raw := strings.TrimSpace(getenv(name))
		if raw == "" {
			continue
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > savant.ContextTokens {
			return errors.New(name + " must be a positive token count within Savant's window")
		}
		*at = n
	}
	raw := getenv("SAGABREAKER_LIVE_QUESTIONS")
	if raw == "" {
		return nil
	}
	live, err := strconv.ParseBool(raw)
	if err != nil {
		return errors.New("SAGABREAKER_LIVE_QUESTIONS must be a boolean")
	}
	if !live {
		return nil
	}
	s.passcode = strings.TrimSpace(getenv("SAGABREAKER_PASSCODE"))
	if s.apiKey == "" || s.passcode == "" {
		return errors.New("live questions require SUBQ_API_KEY and SAGABREAKER_PASSCODE")
	}
	pricing := getenv("SAGABREAKER_RATES_NANOS")
	if pricing == "free" {
		s.rates, err = store.NewFreeRates(savant.Model)
		return err
	}
	parts := strings.Split(pricing, ",")
	if len(parts) != 3 {
		return store.ErrUnpriced
	}
	var rates [3]cost.Price
	for i, part := range parts {
		n, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			return store.ErrUnpriced
		}
		rates[i] = cost.Price(n)
	}
	s.rates, err = store.NewRates(savant.Model, rates[0], rates[1], rates[2])
	return err
}

// admissionSlots is the provider concurrency for every admission
// mode. It must stay at 2: analysis.NewAdmission reserves one of the
// slots for interactive classes (questions, recaps, selected-chapter
// detail) whenever Slots > 1, which is what guarantees a blocked
// background extraction (e.g. a provisioned overview) can never
// starve a question in production. Slots: 1 would reserve nothing.
const admissionSlots = 2

func (s Settings) admission(db *store.Store) (*analysis.Admission, error) {
	if s.Fixture {
		prices, err := store.NewFreeRates(savant.Model)
		if err != nil {
			return nil, err
		}
		return analysis.NewAdmission(db, analysis.AdmissionConfig{Slots: admissionSlots, PerMinute: 600, Rates: prices, Provider: savant.Config{APIKey: "fixture", Transport: fixtureTransport{}}})
	}
	if s.passcode == "" {
		return nil, nil
	}
	return analysis.NewAdmission(db, analysis.AdmissionConfig{Slots: admissionSlots, PerMinute: 6, Rates: s.rates, Split: s.split, Provider: savant.Config{APIKey: s.apiKey}})
}
