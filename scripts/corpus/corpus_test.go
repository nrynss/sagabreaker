package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/corpus"
	"github.com/nrynss/sagabreaker/internal/store"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate test file")
	}
	// scripts/corpus -> repo root is two directories up.
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func runOK(t *testing.T, args []string, env map[string]string) string {
	t.Helper()
	var out strings.Builder
	if err := run(context.Background(), args, envOf(env), &out); err != nil {
		t.Fatalf("run %v: %v\n%s", args, err, out.String())
	}
	return out.String()
}

func runErr(t *testing.T, args []string, env map[string]string, want string) string {
	t.Helper()
	var out strings.Builder
	err := run(context.Background(), args, envOf(env), &out)
	if err == nil {
		t.Fatalf("run %v succeeded, want error containing %q\n%s", args, want, out.String())
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("run %v error = %v, want substring %q", args, err, want)
	}
	return out.String()
}

// syntheticRoot builds a minimal repository root with one edition
// whose file bytes and manifest SHA-256 the caller controls.
func syntheticRoot(t *testing.T, e corpus.Edition, data []byte) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "corpus"), 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "testdata", "stories")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, e.ID+".txt"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal([]corpus.Edition{e})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "corpus", "manifest.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func bellEdition(t *testing.T, data []byte, verified bool, sha string) corpus.Edition {
	t.Helper()
	if sha == "" {
		sha = fmt.Sprintf("%x", sha256.Sum256(data))
	}
	return corpus.Edition{
		ID: "the-bell-book", Title: "The Bell Book", Author: "Sagabreaker",
		Edition: "Original fixture v1", Provenance: "Written for Sagabreaker",
		Rights: "Original project fixture", PermittedUse: "tests",
		Path: "testdata/stories/the-bell-book.txt", SHA256: sha, Verified: verified,
		ChapterStarts: []int{0},
	}
}

const tinyStory = "Chapter 1. Start\nMina opened the ferry office.\n"

func TestDryRunUnpricedWritesNothing(t *testing.T) {
	data := []byte(tinyStory)
	root := syntheticRoot(t, bellEdition(t, data, true, ""), data)
	dataDir := filepath.Join(t.TempDir(), "data")
	out := runOK(t, []string{"-root", root, "-data-dir", dataDir, "-edition", "the-bell-book"}, nil)
	for _, want := range []string{"edition=the-bell-book", "status=pending", "estimate_nanos=unpriced", "input_upper_bound_tokens=", "sha256="} {
		if !strings.Contains(out, want) {
			t.Fatalf("dry-run output missing %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, fmt.Sprintf("%x", sha256.Sum256(data))) {
		t.Fatalf("dry-run output missing provenance checksum:\n%s", out)
	}
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Fatalf("dry run created data dir %s (err=%v)", dataDir, err)
	}
}

func TestDryRunPricedEstimate(t *testing.T) {
	data := []byte(tinyStory)
	root := syntheticRoot(t, bellEdition(t, data, true, ""), data)
	out := runOK(t, []string{"-root", root, "-data-dir", filepath.Join(t.TempDir(), "data")},
		map[string]string{"SAGABREAKER_RATES_NANOS": "10,2,30"})
	if strings.Contains(out, "estimate_nanos=unpriced") || !strings.Contains(out, "total_estimate_nanos=") {
		t.Fatalf("priced dry run not priced:\n%s", out)
	}
	if strings.Contains(out, "total_estimate_nanos=unpriced") {
		t.Fatalf("priced dry run total unpriced:\n%s", out)
	}
}

func TestChecksumMismatchRefused(t *testing.T) {
	data := []byte(tinyStory)
	root := syntheticRoot(t, bellEdition(t, data, true, strings.Repeat("0", 64)), data)
	// Both modes must refuse before any import.
	runErr(t, []string{"-root", root, "-data-dir", filepath.Join(t.TempDir(), "data")}, nil, "SHA-256 mismatch")
	dataDir := filepath.Join(t.TempDir(), "data")
	runErr(t, []string{"-root", root, "-data-dir", dataDir, "-execute"}, nil, "SHA-256 mismatch")
	if _, err := os.Stat(filepath.Join(dataDir, "corpus-ledger.json")); !os.IsNotExist(err) {
		t.Fatalf("refused run wrote a ledger (err=%v)", err)
	}
}

func TestUnverifiedEditionRefused(t *testing.T) {
	data := []byte(tinyStory)
	root := syntheticRoot(t, bellEdition(t, data, false, ""), data)
	runErr(t, []string{"-root", root, "-edition", "the-bell-book"}, nil, "not verified")
	// Unverified entries are skipped, not imported, in an all run.
	out := runOK(t, []string{"-root", root, "-data-dir", filepath.Join(t.TempDir(), "data")}, nil)
	if strings.Contains(out, "edition=the-bell-book status=pending") {
		t.Fatalf("unverified edition entered the plan:\n%s", out)
	}
}

func TestPrecomputeRequiresBudgetAndLiveGates(t *testing.T) {
	data := []byte(tinyStory)
	root := syntheticRoot(t, bellEdition(t, data, true, ""), data)
	dataDir := filepath.Join(t.TempDir(), "data")
	base := []string{"-root", root, "-data-dir", dataDir, "-execute", "-precompute"}
	// No budget: refused before any write.
	runErr(t, append(base, "-fixture"), nil, "-budget-nanos")
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Fatalf("budget refusal created data dir (err=%v)", err)
	}
	// Budget but live without a key: refused before any write.
	runErr(t, append(base, "-budget-nanos", "1000000"),
		map[string]string{"SAGABREAKER_RATES_NANOS": "10,2,30"}, "SUBQ_API_KEY")
	// Live with a key but unpriced: refused (unpriced calls blocked).
	runErr(t, append(base, "-budget-nanos", "1000000"),
		map[string]string{"SUBQ_API_KEY": "test-key-not-real"}, "unpriced")
	// Dry-run precompute is refused outright.
	runErr(t, []string{"-root", root, "-precompute", "-fixture", "-budget-nanos", "1000"}, nil, "requires -execute")
}

func TestParseRatesEnv(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		wantErr bool
		free    bool
	}{
		{"", true, false},
		{"free", false, true},
		{"10,2,30", false, false},
		{"10,2", true, false},
		{"0,0,0", true, false},
		{"-1,2,30", true, false},
		{"x,2,30", true, false},
		{"0,0,30", false, false},
	} {
		card, err := parseRatesEnv(tc.raw)
		if (err != nil) != tc.wantErr || card.free != tc.free {
			t.Errorf("parseRatesEnv(%q) = %+v, %v; wantErr=%v free=%v", tc.raw, card, err, tc.wantErr, tc.free)
		}
	}
}

func readLedger(t *testing.T, dataDir string) ledger {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dataDir, "corpus-ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	var led ledger
	if err := json.Unmarshal(raw, &led); err != nil {
		t.Fatal(err)
	}
	return led
}

func TestImportResumeAndFixturePrecompute(t *testing.T) {
	root := repoRoot(t)
	dataDir := t.TempDir()
	args := []string{"-root", root, "-data-dir", dataDir, "-owner", "corpus-publisher",
		"-edition", "the-bell-book", "-fixture", "-execute", "-precompute", "-budget-nanos", "100000000"}
	out := runOK(t, args, nil)
	for _, want := range []string{"imported work_id=", "precomputed analysis_id=", "provider_mode=fixture"} {
		if !strings.Contains(out, want) {
			t.Fatalf("first run output missing %q:\n%s", want, out)
		}
	}
	led := readLedger(t, dataDir)
	entry := led.Editions["the-bell-book"]
	if entry.WorkID == "" || entry.AnalysisID == "" || !entry.Precomputed || entry.Characters == 0 {
		t.Fatalf("ledger entry after precompute = %+v", entry)
	}
	// The stored work is public and its analysis carries a stage.
	ctx := context.Background()
	db, err := store.Open(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	w, err := db.Work(ctx, "someone-else", entry.WorkID)
	if err != nil || !w.Public {
		t.Fatalf("public work lookup = %+v, %v", w, err)
	}
	snap, err := db.Snapshot(ctx, "corpus-publisher", entry.AnalysisID)
	if err != nil || len(snap.Stages) == 0 {
		t.Fatalf("stored analysis snapshot = %+v, %v", snap, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Resume: identical IDs, both steps skipped, no duplicate work.
	out = runOK(t, args, nil)
	for _, want := range []string{"already imported, skipped", "already precomputed, skipped"} {
		if !strings.Contains(out, want) {
			t.Fatalf("resume output missing %q:\n%s", want, out)
		}
	}
	led2 := readLedger(t, dataDir)
	if got := led2.Editions["the-bell-book"]; got.WorkID != entry.WorkID || got.AnalysisID != entry.AnalysisID {
		t.Fatalf("resume changed ids: %+v -> %+v", entry, got)
	}
}

func TestImportOnlyResume(t *testing.T) {
	root := repoRoot(t)
	dataDir := t.TempDir()
	args := []string{"-root", root, "-data-dir", dataDir, "-edition", "the-bell-book", "-execute"}
	out := runOK(t, args, nil)
	if !strings.Contains(out, "imported work_id=") || strings.Contains(out, "precomputed") {
		t.Fatalf("import-only output:\n%s", out)
	}
	workID := readLedger(t, dataDir).Editions["the-bell-book"].WorkID
	out = runOK(t, args, nil)
	if !strings.Contains(out, "already imported, skipped") {
		t.Fatalf("second import output:\n%s", out)
	}
	if got := readLedger(t, dataDir).Editions["the-bell-book"].WorkID; got != workID {
		t.Fatalf("import-only resume duplicated work: %s -> %s", workID, got)
	}
}

func bellSHA(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "testdata", "stories", "the-bell-book.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func scarletSHA(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "testdata", "stories", "a-study-in-scarlet.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func ledgerEntryFor(t *testing.T, dataDir, id string) (ledgerEntry, bool) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dataDir, "corpus-ledger.json"))
	if os.IsNotExist(err) {
		return ledgerEntry{}, false
	}
	if err != nil {
		t.Fatal(err)
	}
	var led ledger
	if err := json.Unmarshal(raw, &led); err != nil {
		t.Fatal(err)
	}
	e, ok := led.Editions[id]
	return e, ok
}

func noPublicWorkWithHash(t *testing.T, dataDir, hash string) {
	t.Helper()
	db, err := store.Open(context.Background(), dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, _, err := db.PublicEditionByHash(context.Background(), hash); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("public work lookup err = %v, want ErrNotFound (hash %s)", err, hash)
	}
}

// MAJOR 3: budget gate runs BEFORE import for that edition.
func TestBudgetRefusalLeavesEditionUnwritten(t *testing.T) {
	root := repoRoot(t)
	dataDir := t.TempDir()
	args := []string{"-root", root, "-data-dir", dataDir, "-edition", "the-bell-book",
		"-fixture", "-execute", "-precompute", "-budget-nanos", "1"}
	runErr(t, args, nil, "refused before opening the store")
	// All-refused preflight: the store was never opened, so the
	// data dir is literally untouched — no database skeleton
	// (sagabreaker/sagabreaker.db) and no ledger file.
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Fatalf("all-refused precompute wrote %q into the data dir, want nothing written", e.Name())
	}
	if e, ok := ledgerEntryFor(t, dataDir, "the-bell-book"); ok {
		t.Fatalf("ledger entry exists for refused edition: %+v", e)
	}
	// Per-edition atomicity: with a budget between the Bell
	// (~2.05M: 8433*10 + 65536*30 at fixture rates and the current
	// output cap) and Scarlet (~4.56M) fixture upper bounds, Bell
	// completes and Scarlet is refused unwritten.
	dataDir2 := t.TempDir()
	args2 := []string{"-root", root, "-data-dir", dataDir2,
		"-fixture", "-execute", "-precompute", "-budget-nanos", "3000000"}
	runErr(t, args2, nil, "a-study-in-scarlet")
	bell, ok := ledgerEntryFor(t, dataDir2, "the-bell-book")
	if !ok || !bell.Precomputed {
		t.Fatalf("bell entry after mixed run = %+v ok=%v, want precomputed", bell, ok)
	}
	if e, ok := ledgerEntryFor(t, dataDir2, "a-study-in-scarlet"); ok {
		t.Fatalf("scarlet ledger entry exists for refused edition: %+v", e)
	}
	noPublicWorkWithHash(t, dataDir2, scarletSHA(t))
}

// Ledger loss: re-import adopts the existing public copy (same ID),
// and a different owner refuses instead of duplicating.
func TestLedgerLossAdoption(t *testing.T) {
	root := repoRoot(t)
	dataDir := t.TempDir()
	args := []string{"-root", root, "-data-dir", dataDir, "-edition", "the-bell-book",
		"-fixture", "-execute", "-precompute", "-budget-nanos", "100000000"}
	runOK(t, args, nil)
	entry, ok := ledgerEntryFor(t, dataDir, "the-bell-book")
	if !ok || entry.WorkID == "" {
		t.Fatalf("entry after first import = %+v ok=%v", entry, ok)
	}
	if err := os.Remove(filepath.Join(dataDir, "corpus-ledger.json")); err != nil {
		t.Fatal(err)
	}
	out := runOK(t, args, nil)
	if !strings.Contains(out, "adopted work_id="+entry.WorkID) {
		t.Fatalf("ledger-loss rerun did not adopt same work %s:\n%s", entry.WorkID, out)
	}
	if got, ok := ledgerEntryFor(t, dataDir, "the-bell-book"); !ok || got.WorkID != entry.WorkID {
		t.Fatalf("adopted entry = %+v ok=%v, want work %s", got, ok, entry.WorkID)
	}
	// Owner mismatch refuses rather than duplicating under a new owner.
	if err := os.Remove(filepath.Join(dataDir, "corpus-ledger.json")); err != nil {
		t.Fatal(err)
	}
	argsOther := []string{"-root", root, "-data-dir", dataDir, "-owner", "someone-else",
		"-edition", "the-bell-book", "-fixture", "-execute", "-precompute", "-budget-nanos", "100000000"}
	runErr(t, argsOther, nil, "already exists as work")
	if e, ok := ledgerEntryFor(t, dataDir, "the-bell-book"); ok {
		t.Fatalf("owner-mismatch run wrote ledger entry: %+v", e)
	}
}

// save() is a no-op unless put() marked the ledger dirty, so
// refused/read-only runs never create or rewrite the file.
// -reindex is the deliberate operator action: it requires -execute and
// replaces the stored index from the current parse.
func TestReindexRequiresExecuteAndReplacesIndex(t *testing.T) {
	data := []byte("Preface.\n\nSTAVE I: Marley's Ghost\n\nOne.\n\nSTAVE II: The First\n\nTwo.\n")
	root := syntheticRoot(t, bellEdition(t, data, true, ""), data)
	dataDir := filepath.Join(t.TempDir(), "data")
	runErr(t, []string{"-root", root, "-data-dir", dataDir, "-reindex"}, nil, "-execute")
	runOK(t, []string{"-root", root, "-data-dir", dataDir, "-edition", "the-bell-book", "-execute"}, nil)
	// A precompute record from the old one-chapter index must be cleared by
	// -reindex, so a combined -precompute run rebuilds instead of skipping.
	led, err := loadLedger(filepath.Join(dataDir, "corpus-ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	entry := led.Editions["the-bell-book"]
	entry.Precomputed, entry.ProviderMode = true, "fixture"
	entry.AnalysisID, entry.SessionID = "analysis-old", "session-old"
	led.put(entry)
	if err := led.save(); err != nil {
		t.Fatal(err)
	}
	out := runOK(t, []string{"-root", root, "-data-dir", dataDir, "-edition", "the-bell-book", "-execute", "-reindex"}, nil)
	if !strings.Contains(out, "reindexed") || !strings.Contains(out, "chapters=2") {
		t.Fatalf("reindex output:\n%s", out)
	}
	got := readLedger(t, dataDir).Editions["the-bell-book"]
	if got.Precomputed || got.ProviderMode != "" || got.AnalysisID != "" || got.SessionID != "" {
		t.Fatalf("reindex did not clear the precompute record: %+v", got)
	}
	entry = got
	db, err := store.Open(t.Context(), dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	chs, err := db.Chapters(t.Context(), "corpus-publisher", entry.WorkID)
	if err != nil || len(chs) != 2 || chs[0].Title != "STAVE I: Marley's Ghost" {
		t.Fatalf("chapters after reindex = %+v, %v", chs, err)
	}
}

func TestResetPartVariationsRequiresExecuteAndAdvancesEpoch(t *testing.T) {
	data := []byte(tinyStory)
	root := syntheticRoot(t, bellEdition(t, data, true, ""), data)
	dataDir := filepath.Join(t.TempDir(), "data")
	runErr(t, []string{"-root", root, "-data-dir", dataDir, "-reset-part-variations"}, nil, "-execute")
	runOK(t, []string{"-root", root, "-data-dir", dataDir, "-edition", "the-bell-book", "-execute"}, nil)
	out := runOK(t, []string{"-root", root, "-data-dir", dataDir, "-edition", "the-bell-book", "-execute", "-reset-part-variations"}, nil)
	if !strings.Contains(out, "cleared_part_variations") || !strings.Contains(out, "epoch=1") {
		t.Fatalf("reset output:\n%s", out)
	}
	out = runOK(t, []string{"-root", root, "-data-dir", dataDir, "-edition", "the-bell-book", "-execute", "-reset-part-variations"}, nil)
	if !strings.Contains(out, "epoch=2") {
		t.Fatalf("second reset did not advance the epoch:\n%s", out)
	}
	entry := readLedger(t, dataDir).Editions["the-bell-book"]
	db, err := store.Open(t.Context(), dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if epoch, err := db.PartVariationEpoch(t.Context(), entry.WorkID); err != nil || epoch != 2 {
		t.Fatalf("stored epoch = %d, %v; want 2", epoch, err)
	}
}

func TestLedgerSaveOnlyWhenDirty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "corpus-ledger.json")
	led, err := loadLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := led.save(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("clean ledger save created %s (err=%v)", path, err)
	}
	led.put(ledgerEntry{EditionID: "the-bell-book", SHA256: "abc"})
	if !led.dirty {
		t.Fatal("put did not mark ledger dirty")
	}
	if err := led.save(); err != nil {
		t.Fatal(err)
	}
	if led.dirty {
		t.Fatal("save did not clear dirty flag")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("dirty save did not create ledger: %v", err)
	}
	// Reload and re-save without mutation: file untouched.
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	led2, err := loadLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := led2.save(); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("clean re-save rewrote the ledger")
	}
}
