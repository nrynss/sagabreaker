package analysis

import (
	"errors"
	"reflect"
	"testing"

	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/savant"
)

func TestSplitPlan(t *testing.T) {
	chapters := func(volumes ...int) []ingest.Chapter {
		out := make([]ingest.Chapter, len(volumes))
		for i, v := range volumes {
			out[i] = ingest.Chapter{Ordinal: i + 1, Volume: v}
		}
		return out
	}
	for name, c := range map[string]struct {
		volumes, tokens []int
		target          int
		want            []Span
		err             error
	}{
		"two even parts":              {[]int{1, 1, 1, 1}, []int{5, 5, 5, 5}, 10, []Span{{1, 2}, {3, 4}}, nil},
		"three parts":                 {[]int{1, 1, 1, 1, 1, 1}, []int{5, 5, 5, 5, 5, 5}, 10, []Span{{1, 2}, {3, 4}, {5, 6}}, nil},
		"four parts":                  {[]int{1, 1, 1, 1}, []int{9, 9, 9, 9}, 10, []Span{{1, 1}, {2, 2}, {3, 3}, {4, 4}}, nil},
		"more than four parts":        {[]int{1, 1, 1, 1, 1}, []int{9, 9, 9, 9, 9}, 10, nil, savant.ErrOversize},
		"volumes before evenness":     {[]int{1, 1, 1, 2, 2}, []int{3, 3, 3, 3, 3}, 10, []Span{{1, 3}, {4, 5}}, nil},
		"chapters before extra part":  {[]int{1, 2, 2, 2, 3}, []int{1, 6, 6, 6, 1}, 13, []Span{{1, 3}, {4, 5}}, nil},
		"large chapter alone":         {[]int{1, 1, 1}, []int{1, 20, 1}, 10, nil, nil},
		"one chapter":                 {[]int{1}, []int{20}, 10, nil, savant.ErrOversize},
		"fits but refused as a whole": {[]int{1, 1, 1}, []int{1, 1, 1}, 10, []Span{{1, 2}, {3, 3}}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := SplitPolicy{PartTokens: c.target}.Plan(chapters(c.volumes...), c.tokens)
			if !errors.Is(err, c.err) {
				t.Fatalf("err = %v, want %v", err, c.err)
			}
			if c.want != nil && !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
			next := 1
			for _, s := range got {
				if s.From != next || s.To < s.From {
					t.Fatalf("parts do not follow each other: %v", got)
				}
				next = s.To + 1
			}
			if err == nil && next != len(c.volumes)+1 {
				t.Fatalf("parts miss chapters: %v", got)
			}
		})
	}
}
