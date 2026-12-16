package analysis

import (
	"testing"

	"github.com/nrynss/sagabreaker/internal/store"
)

// Parts fold onto their stage: once every part is committed the stage is
// committed, even over an older failed base row; the overview still needs its
// combine call, so its parts alone are not enough.
func TestFoldPartsStatus(t *testing.T) {
	db, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &DetailService{db: db}
	part := func(id string, lo, hi int, rev int64) store.StageJob {
		return store.StageJob{ID: id, RangeLo: lo, RangeHi: hi, Revision: rev, Status: store.StageCommitted}
	}
	base := func(status string) []store.StageJob {
		return []store.StageJob{{ID: "base", RangeLo: 1, RangeHi: 4, Status: status}}
	}
	for name, tt := range map[string]struct {
		stage  string
		base   []store.StageJob
		rows   []store.StageJob
		total  int
		status string
	}{
		"all parts commit the stage": {
			stage: "scenes", rows: []store.StageJob{part("a", 1, 2, 1), part("b", 3, 4, 2)}, total: 4, status: store.StageCommitted,
		},
		"parts cover a failed base": {
			stage: "scenes", base: base(store.StageFailed), rows: []store.StageJob{part("a", 1, 2, 1), part("b", 3, 4, 2)}, total: 4, status: store.StageCommitted,
		},
		"overview still needs its combine": {
			stage: "overview", rows: []store.StageJob{part("a", 1, 2, 1), part("b", 3, 4, 2)}, total: 4, status: store.StagePending,
		},
		"a failed part fails the stage": {
			stage: "scenes", rows: []store.StageJob{part("a", 1, 2, 1), {ID: "b", RangeLo: 3, RangeHi: 4, Status: store.StageFailed}}, total: 4, status: store.StageFailed,
		},
		"missing coverage is not committed": {
			stage: "scenes", rows: []store.StageJob{part("a", 1, 2, 1)}, total: 4, status: store.StagePending,
		},
	} {
		t.Run(name, func(t *testing.T) {
			st := StageStatus{Stage: tt.stage, Status: store.StagePending}
			s.foldParts(t.Context(), "owner", &st, tt.base, tt.rows, tt.total)
			if st.Status != tt.status {
				t.Fatalf("status = %q, want %q (parts %+v)", st.Status, tt.status, st.Parts)
			}
			if tt.status == store.StageCommitted && st.Revision == 0 {
				t.Fatalf("committed without a revision: %+v", st)
			}
		})
	}
}
