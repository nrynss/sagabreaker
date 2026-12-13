package app

import (
	"strings"
	"testing"
)

// TestOperatorEmailSettings (T9.2): SAGABREAKER_OPERATOR_EMAILS loads
// canonicalised into Settings; empty means nobody is an operator and
// a malformed entry fails startup.
func TestOperatorEmailSettings(t *testing.T) {
	env := map[string]string{"SAGABREAKER_DATA_DIR": t.TempDir()}
	s, err := LoadSettings(func(k string) string { return env[k] })
	if err != nil || len(s.operators) != 0 {
		t.Fatalf("unset: operators=%v err=%v", s.operators, err)
	}
	env["SAGABREAKER_OPERATOR_EMAILS"] = " Op@Example.COM ,second@x.dev "
	s, err = LoadSettings(func(k string) string { return env[k] })
	if err != nil || len(s.operators) != 2 || !s.operators["op@example.com"] || !s.operators["second@x.dev"] {
		t.Fatalf("parsed: operators=%v err=%v", s.operators, err)
	}
	env["SAGABREAKER_OPERATOR_EMAILS"] = "not-an-email"
	if _, err := LoadSettings(func(k string) string { return env[k] }); err == nil ||
		!strings.Contains(err.Error(), "SAGABREAKER_OPERATOR_EMAILS") {
		t.Fatalf("malformed: err=%v", err)
	}
}
