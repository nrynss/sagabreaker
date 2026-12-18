package atlas

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/savant"
)

// Every atlas stage attributes a rejected candidate to itself, and the
// job error an operator reads keeps that stage name. All five stages still
// unwrap to the shared ErrInvalid sentinel.
func TestStageInvalidErrorsNameTheirStage(t *testing.T) {
	doc, err := ingest.Parse(bellSource(t))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		stage string
		parse func() error
	}{
		{"overview", func() error {
			_, _, _, err := parseCandidate("a1", doc, 1, []byte(`{}`))
			return err
		}},
		{"scenes", func() error {
			_, _, _, err := parseScenesCandidate("a1", sceneRegistry{}, doc, 1, 1, 1, false, []byte(`{}`))
			return err
		}},
		{"beats", func() error {
			_, _, _, err := parseDetailCandidate("a1", detailRegistry{}, doc, 1, 1, 1, 0, []byte(`{}`))
			return err
		}},
		{"continuity", func() error {
			_, _, _, err := parseContinuityCandidate("a1", continuityRegistry{}, doc, 1, 1, 1, []byte(`{}`))
			return err
		}},
		{"illustrations", func() error {
			_, _, _, err := parseIllustrationsCandidate("a1", illustrationRegistry{}, doc, 1, 1, 1, false, nil, []byte(`{}`))
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.stage, func(t *testing.T) {
			err := tc.parse()
			if err == nil {
				t.Fatal("malformed candidate accepted")
			}
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("errors.Is(%v, ErrInvalid) = false", err)
			}
			var stageErr *StageInvalidError
			if !errors.As(err, &stageErr) {
				t.Fatalf("%v is not a *StageInvalidError", err)
			}
			if stageErr.Stage != tc.stage {
				t.Fatalf("stage = %q, want %q", stageErr.Stage, tc.stage)
			}
			want := "atlas: invalid " + tc.stage + " candidate"
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q does not name the stage (%q)", err, want)
			}
			if tc.stage != "overview" && strings.Contains(err.Error(), "overview") {
				t.Fatalf("%s error names the overview stage: %v", tc.stage, err)
			}
			// The job row stores the same text through this wrapper
			// (internal/analysis/jobs.go).
			jobErr := fmt.Errorf("%w: %v", savant.ErrOutput, err)
			if !strings.Contains(jobErr.Error(), want) {
				t.Fatalf("job error %q lost the stage name", jobErr)
			}
		})
	}
}
