// Corpus import and precompute for public editions (T6.3).
//
//	go run ./scripts/corpus [flags]
//
// Default is a dry run: it validates the checked-in manifest
// (corpus/manifest.json), verifies every selected edition's SHA-256
// against the local testdata file, prints provenance and a
// byte-based upper-bound cost estimate for one whole-work overview
// extraction per edition, and writes nothing.
//
//	-execute            actually import into the store at -data-dir
//	-reindex            with -execute, replace the stored volume/chapter
//	                    index of the selected editions from the current
//	                    parser, then re-index. While the stored index is
//	                    one chapter, the materialized chapter-1 cast is
//	                    deleted and committed through_chapter=1 stage
//	                    rows are superseded (returned to pending) because
//	                    both were made when chapter 1 was the whole book;
//	                    the atlas stages must be rebuilt afterwards.
//	                    Clears the ledger's precompute record, so a
//	                    combined -precompute run builds a fresh overview
//	                    instead of skipping it.
//	-precompute         with -execute, also run the overview stage so
//	                    the stored atlas can be served with no
//	                    provider call. Requires -budget-nanos > 0
//	                    (refused otherwise, before any write).
//	-budget-nanos N     operator budget ceiling in USD nanodollars
//	                    for this precompute run (store charge units).
//	                    Checked BEFORE importing that edition: an
//	                    edition whose priced upper bound exceeds it
//	                    is refused unwritten (no work row, no ledger
//	                    entry, no provider call). Editions are
//	                    atomic per run step: earlier editions in
//	                    the same run already done remain done. If
//	                    EVERY selected edition is refused, the run
//	                    exits before opening the store and writes
//	                    nothing at all (no database, no ledger).
//	-fixture            offline fixture provider (no network, no key;
//	                    SAGABREAKER_FIXTURE=true also selects it).
//	                    Only the-bell-book has a fixture story spec;
//	                    other editions fail the stage visibly.
//	-live (default)     SUBQ_API_KEY + SAGABREAKER_RATES_NANOS are
//	                    required for precompute and are never printed.
//	-edition ID         restrict to one edition (repeatable).
//	-data-dir DIR       store root (default $SAGABREAKER_DATA_DIR or ./data)
//	-owner OWNER        publisher owner recorded on public editions
//	-root DIR           repository root holding corpus/ and testdata/
//
// Resumability: a ledger at <data-dir>/corpus-ledger.json records,
// per edition, the SHA-256, work/analysis/session IDs and
// precompute state. Re-runs skip editions whose ledger checksum
// still matches the manifest and whose work still exists in the
// store; a checksum change is a hard refusal. If the ledger is
// lost, an existing public edition with the same SHA-256 is
// adopted (same owner required) instead of duplicated. The ledger lives in
// the data directory so backups/restores carry it (back it up
// together with the database; see docs/operations.md). Import is
// the only write in a plain -execute run and needs no budget;
// precompute additionally needs -execute, -budget-nanos and either
// -fixture or a live key with a priced rate card. Unpriced calls
// are blocked: without SAGABREAKER_RATES_NANOS a dry run reports
// token bounds as "unpriced" and a live precompute is refused.
//
// Publication of a live-precomputed edition is an explicit operator
// action: running with -execute is that action. This program never
// publishes or submits anything on its own.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nrynss/keel/cost"
	"github.com/nrynss/sagabreaker/corpus"
	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/atlas"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
	"github.com/nrynss/sagabreaker/prompts"
	"github.com/nrynss/sagabreaker/tests/e2e"
)

// overviewTaskText mirrors the task text atlas.Service.Run sends, so
// the dry-run byte estimate tracks the real overview request. The
// stage appends "\nrange:1-N\nregistry:<hash>" (internal/analysis);
// the estimate includes that suffix shape with the empty-registry
// hash. It is an upper bound either way (see estimateEdition).
const overviewTaskText = "Extract a bounded overview from the supplied source only: at most 20 central " +
	"characters with first-appearance evidence and aliases, at most 50 major beats and at " +
	"most 10 threads. Use local keys only (c1, b1, t1). Keep distinct people separate " +
	"even when they share a title; mark unresolved identities unresolved instead of merging."

// overviewOutputTokens must equal the output cap dispatch actually
// uses: the overview Spec leaves MaxOutputTokens zero, so analysis
// applies DefaultMaxOutputTokens. Importing the constant keeps the
// dry-run estimate and the live reservation identical by construction.
const overviewOutputTokens = analysis.DefaultMaxOutputTokens

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

type ledgerEntry struct {
	EditionID       string `json:"edition_id"`
	SHA256          string `json:"sha256"`
	Title           string `json:"title"`
	Provenance      string `json:"provenance"`
	WorkID          string `json:"work_id,omitempty"`
	AnalysisID      string `json:"analysis_id,omitempty"`
	SessionID       string `json:"session_id,omitempty"`
	Owner           string `json:"owner,omitempty"`
	ProviderMode    string `json:"provider_mode,omitempty"` // fixture|live, when precomputed
	Precomputed     bool   `json:"precomputed,omitempty"`
	PrecomputeError string `json:"precompute_error,omitempty"`
	Characters      int    `json:"characters,omitempty"`
	Revision        int64  `json:"revision,omitempty"`
	UpdatedAt       string `json:"updated_at,omitempty"`
}

type ledger struct {
	Version  int                    `json:"version"`
	Editions map[string]ledgerEntry `json:"editions"`
	path     string                 `json:"-"`
	dirty    bool                   `json:"-"`
}

// put records an entry and marks the ledger mutated. save only
// writes when dirty, so read-only/refused runs never create or
// rewrite the ledger file.
func (l *ledger) put(e ledgerEntry) {
	if l.Editions == nil {
		l.Editions = map[string]ledgerEntry{}
	}
	l.Editions[e.EditionID] = e
	l.dirty = true
}

func loadLedger(path string) (*ledger, error) {
	l := &ledger{Version: 1, Editions: map[string]ledgerEntry{}, path: path}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, l); err != nil {
		return nil, fmt.Errorf("corpus ledger %s: %w", path, err)
	}
	if l.Editions == nil {
		l.Editions = map[string]ledgerEntry{}
	}
	l.path = path
	return l, nil
}

func (l *ledger) save() error {
	if !l.dirty {
		return nil
	}
	l.Version = 1
	raw, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	tmp := l.path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, l.path); err != nil {
		return err
	}
	l.dirty = false
	return nil
}

type planEdition struct {
	ed          corpus.Edition
	data        []byte
	sha256      string
	budget      savant.Budget
	estimateErr error
	upperNanos  *big.Int // nil when unpriced or oversize
	priced      bool
	free        bool
	entry       ledgerEntry
	haveEntry   bool
}

type ratesCard struct {
	input, cached, output int64
	free                  bool
}

func (r *ratesCard) store() (store.Rates, error) {
	if r.free {
		return store.NewFreeRates(savant.Model)
	}
	return store.NewRates(savant.Model, cost.Price(r.input), cost.Price(r.cached), cost.Price(r.output))
}

// parseRatesEnv mirrors internal/app's SAGABREAKER_RATES_NANOS rules:
// "free", or three comma-separated non-negative nanodollar rates per
// token (input, cached input, output), not all zero. Anything else
// is unpriced; callers decide whether unpriced is fatal.
func parseRatesEnv(raw string) (ratesCard, error) {
	raw = strings.TrimSpace(raw)
	if raw == "free" {
		return ratesCard{free: true}, nil
	}
	parts := strings.Split(raw, ",")
	if len(parts) != 3 {
		return ratesCard{}, store.ErrUnpriced
	}
	var v [3]int64
	for i, p := range parts {
		n, err := strconv.ParseInt(strings.TrimSpace(p), 10, 64)
		if err != nil || n < 0 {
			return ratesCard{}, store.ErrUnpriced
		}
		v[i] = n
	}
	if v[0] == 0 && v[1] == 0 && v[2] == 0 {
		return ratesCard{}, store.ErrUnpriced
	}
	return ratesCard{input: v[0], cached: v[1], output: v[2]}, nil
}

// upperBoundNanos prices savant's byte upper bound (never the fit estimate) the way
// store.ReserveCharge does: every input token at max(input, cached),
// plus the output cap at the output rate.
func upperBoundNanos(b savant.Budget, r ratesCard) *big.Int {
	if r.free {
		return big.NewInt(0)
	}
	in := big.NewInt(int64(b.InputUpperBound))
	in.Mul(in, big.NewInt(max(r.input, r.cached)))
	out := big.NewInt(int64(b.OutputLimit))
	out.Mul(out, big.NewInt(r.output))
	return in.Add(in, out)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "corpus:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer) error {
	flags := flag.NewFlagSet("corpus", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	root := flags.String("root", ".", "repository root holding corpus/ and testdata/")
	owner := flags.String("owner", "corpus-publisher", "publisher owner recorded on public editions")
	dataDir := flags.String("data-dir", "", "store root (default $SAGABREAKER_DATA_DIR or ./data)")
	var only multiFlag
	flags.Var(&only, "edition", "restrict to this edition id (repeatable)")
	execute := flags.Bool("execute", false, "actually import (and, with -precompute, precompute)")
	reindex := flags.Bool("reindex", false, "replace stored chapter/volume indexes for selected editions, then re-index")
	resetVariations := flags.Bool("reset-part-variations", false, "clear recorded part-request variation failures for selected editions (advances their epoch; no stage row is deleted)")
	precompute := flags.Bool("precompute", false, "run the overview stage for imported editions")
	fixtureFlag := flags.Bool("fixture", false, "offline fixture provider: no network, no key")
	budgetNanos := flags.Int64("budget-nanos", 0, "operator budget ceiling in USD nanodollars for precompute")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(flags.Args(), " "))
	}
	if strings.TrimSpace(*owner) == "" {
		return errors.New("-owner must not be empty")
	}
	if *dataDir == "" {
		*dataDir = getenv("SAGABREAKER_DATA_DIR")
	}
	if *dataDir == "" {
		*dataDir = "data"
	}
	fixture := *fixtureFlag
	if raw := getenv("SAGABREAKER_FIXTURE"); raw != "" {
		envFixture, err := strconv.ParseBool(raw)
		if err != nil {
			return errors.New("SAGABREAKER_FIXTURE must be a boolean")
		}
		fixture = fixture || envFixture
	}
	if *precompute && !*execute {
		return errors.New("-precompute requires -execute: a dry run never calls the provider")
	}
	if *reindex && !*execute {
		return errors.New("-reindex requires -execute: replacing a stored index is a write")
	}
	if *resetVariations && (!*execute || *reindex || *precompute) {
		return errors.New("-reset-part-variations requires -execute and cannot be combined with -reindex or -precompute")
	}
	if *budgetNanos < 0 {
		return errors.New("-budget-nanos must not be negative")
	}
	if *precompute && *budgetNanos == 0 {
		return errors.New("-precompute requires an explicit -budget-nanos > 0 (refusing to spend without an operator budget)")
	}

	// Rate card for priced estimates and live admission. Fixture
	// runs price at e2e's fixture rates and are-labelled as such.
	var card ratesCard
	var cardErr error
	priced := true
	if fixture {
		card = ratesCard{input: e2e.RateInput, cached: e2e.RateCached, output: e2e.RateOutput}
	} else {
		card, cardErr = parseRatesEnv(getenv("SAGABREAKER_RATES_NANOS"))
		if cardErr != nil {
			priced = false
		}
	}
	apiKey := ""
	if !fixture {
		apiKey = strings.TrimSpace(getenv("SUBQ_API_KEY"))
	}
	if *precompute && !fixture {
		// Live gates, checked before any write.
		if apiKey == "" {
			return errors.New("live precompute requires SUBQ_API_KEY (or use -fixture for the offline path)")
		}
		if cardErr != nil {
			return errors.New("live precompute is unpriced: set SAGABREAKER_RATES_NANOS to \"input,cached,output\" nanodollars per token or \"free\"")
		}
	}

	plans, err := loadPlans(*root, only, card, priced)
	if err != nil {
		return err
	}

	ledgerPath := filepath.Join(*dataDir, "corpus-ledger.json")
	led, err := loadLedger(ledgerPath)
	if err != nil {
		return err
	}
	for i := range plans {
		if e, ok := led.Editions[plans[i].ed.ID]; ok {
			plans[i].entry, plans[i].haveEntry = e, true
		}
	}
	mode := "live"
	if fixture {
		mode = "fixture"
	}
	fmt.Fprintf(stdout, "mode=%s execute=%v precompute=%v owner=%s data_dir=%s\n", mode, *execute, *precompute, *owner, *dataDir)

	if !*execute {
		total := big.NewInt(0)
		allPriced := true
		for _, p := range plans {
			status := "pending"
			if p.haveEntry && p.entry.Precomputed && p.entry.SHA256 == p.sha256 {
				status = "precomputed"
			} else if p.haveEntry && p.entry.WorkID != "" && p.entry.SHA256 == p.sha256 {
				status = "imported"
			}
			price := "unpriced"
			switch {
			case p.estimateErr != nil:
				price = "oversize"
				allPriced = false
			case p.free:
				price = "free"
			case p.priced:
				price = p.upperNanos.String()
				total.Add(total, p.upperNanos)
			default:
				allPriced = false
			}
			fmt.Fprintf(stdout, "edition=%s status=%s title=%q provenance=%q sha256=%s bytes=%d input_upper_bound_tokens=%d output_limit_tokens=%d estimate_nanos=%s est_input_tokens=%d\n",
				p.ed.ID, status, p.ed.Title, p.ed.Provenance, p.sha256, len(p.data), p.budget.InputUpperBound, p.budget.OutputLimit, price, p.budget.EstimatedInputTokens)
		}
		totalStr := "unpriced"
		if allPriced {
			totalStr = total.String()
		}
		fmt.Fprintf(stdout, "dry-run: no writes, no provider calls. editions=%d total_estimate_nanos=%s. Re-run with -execute [-precompute -budget-nanos N] to apply.\n", len(plans), totalStr)
		return nil
	}

	if *precompute {
		// All-refused preflight, from files+rates+ledger only:
		// if every selected edition would be refused by the
		// per-edition budget gate, refuse BEFORE opening the
		// store so the run literally writes nothing (no database
		// skeleton, no ledger file). Ledger-marked-precomputed
		// editions count as runnable here (they spend nothing if
		// their stage is still committed; the per-edition gate
		// after Open still applies otherwise). Mixed runs keep
		// per-edition atomicity below.
		runnable := 0
		var refused []string
		for _, p := range plans {
			switch {
			case p.haveEntry && p.entry.Precomputed:
				runnable++
			case p.estimateErr != nil:
				refused = append(refused, fmt.Sprintf("%s: estimate failed (%v)", p.ed.ID, p.estimateErr))
			case p.priced && !p.free && p.upperNanos != nil && p.upperNanos.Cmp(big.NewInt(*budgetNanos)) > 0:
				refused = append(refused, fmt.Sprintf("%s: upper bound %s > budget %d", p.ed.ID, p.upperNanos.String(), *budgetNanos))
			default:
				runnable++
			}
		}
		if runnable == 0 && len(plans) > 0 {
			return fmt.Errorf("precompute refused before opening the store: every selected edition exceeds the operator budget or cannot be estimated (%s); nothing written", strings.Join(refused, "; "))
		}
	}

	db, err := store.Open(ctx, *dataDir)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	if *resetVariations {
		// Deliberate operator step for the #150 variation chain: advance
		// each selected edition's epoch so recorded failures stop matching.
		// No stage row, saved reply or billing record is deleted.
		for i := range plans {
			p := &plans[i]
			if !p.haveEntry || p.entry.WorkID == "" {
				return fmt.Errorf("edition %s has no imported work in the ledger; nothing to reset", p.ed.ID)
			}
			epoch, err := db.BumpPartVariationEpoch(ctx, *owner, p.entry.WorkID)
			if err != nil {
				return fmt.Errorf("reset part variations for edition %s: %w", p.ed.ID, err)
			}
			fmt.Fprintf(stdout, "edition=%s cleared_part_variations work_id=%s epoch=%d\n", p.ed.ID, p.entry.WorkID, epoch)
		}
		return nil
	}

	var failures []string
	for i := range plans {
		p := &plans[i]
		if err := executeEdition(ctx, p, db, led, execConfig{
			owner: *owner, fixture: fixture, apiKey: apiKey, card: card,
			budgetNanos: *budgetNanos, precompute: *precompute, reindex: *reindex, stdout: stdout,
		}); err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", p.ed.ID, err))
			fmt.Fprintf(stdout, "edition=%s failed=%q\n", p.ed.ID, err.Error())
		}
		if err := led.save(); err != nil {
			return fmt.Errorf("save corpus ledger: %w", err)
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("%d edition(s) failed: %s", len(failures), strings.Join(failures, "; "))
	}
	return nil
}

type execConfig struct {
	owner       string
	fixture     bool
	apiKey      string
	card        ratesCard
	budgetNanos int64
	precompute  bool
	reindex     bool
	stdout      io.Writer
}

func executeEdition(ctx context.Context, p *planEdition, db *store.Store, led *ledger, cfg execConfig) error {
	now := time.Now().UTC().Format(time.RFC3339)
	entry := p.entry
	if p.haveEntry && entry.SHA256 != "" && entry.SHA256 != p.sha256 {
		return fmt.Errorf("checksum mismatch against ledger: manifest sha256 %s, ledger recorded %s (refusing to re-import a changed edition under the recorded work id)", p.sha256, entry.SHA256)
	}
	if p.haveEntry && entry.Owner != "" && entry.Owner != cfg.owner {
		return fmt.Errorf("ledger entry for %s was recorded under owner %q, not %q (refusing to create a second public copy under a different owner; remove the ledger entry to re-home it)", p.ed.ID, entry.Owner, cfg.owner)
	}
	if cfg.reindex {
		// The new boundaries make the stored atlas stages stale: forget the
		// precompute record so a combined run builds a fresh overview instead
		// of skipping it. Old analyses stay in the store until replaced.
		entry.Precomputed = false
		entry.PrecomputeError = ""
		entry.ProviderMode = ""
		entry.AnalysisID = ""
		entry.SessionID = ""
	}
	imported := false
	if entry.WorkID != "" {
		if w, err := db.Work(ctx, cfg.owner, entry.WorkID); err == nil && w.EditionHash == p.sha256 {
			imported = true
		} else if err == nil {
			return fmt.Errorf("ledger work %s has edition_hash %s, want %s", entry.WorkID, w.EditionHash, p.sha256)
		}
		// Work missing from the store (e.g. restored database
		// without the matching rows): fall through and re-import,
		// replacing the stale ledger entry below.
	}
	// Already-precomputed editions spend nothing this run, so the
	// budget gate below does not apply to them.
	alreadyPrecomputed := false
	if cfg.precompute && entry.Precomputed && entry.AnalysisID != "" {
		if snap, err := db.Snapshot(ctx, cfg.owner, entry.AnalysisID); err == nil && len(snap.Stages) > 0 {
			alreadyPrecomputed = true
		}
	}
	// Budget gate BEFORE any write for this edition (import,
	// adoption or ledger): a refused edition stays unwritten.
	// Earlier editions in the same run are already done and remain.
	if cfg.precompute && !alreadyPrecomputed {
		if p.estimateErr != nil {
			return fmt.Errorf("precompute refused before import: overview estimate failed (%v); editions are never truncated to fit and nothing was written for this edition", p.estimateErr)
		}
		if p.priced && !p.free && p.upperNanos != nil && p.upperNanos.Cmp(big.NewInt(cfg.budgetNanos)) > 0 {
			return fmt.Errorf("precompute refused before import: priced upper bound %s nanos exceeds operator budget %d nanos (no import, no ledger entry, no provider call for this edition)", p.upperNanos.String(), cfg.budgetNanos)
		}
	}
	if !imported {
		verb := "imported"
		workID := ""
		// Ledger-loss adoption: reuse an existing public copy of
		// these exact bytes instead of minting a duplicate. A copy
		// under a different owner still refuses.
		if existing, existingOwner, err := db.PublicEditionByHash(ctx, p.sha256); err == nil {
			if existingOwner != cfg.owner {
				return fmt.Errorf("public edition sha256=%s already exists as work %s under owner %q, not %q (refusing to create a duplicate public copy)", p.sha256, existing.ID, existingOwner, cfg.owner)
			}
			workID = existing.ID
			verb = "adopted"
		} else if !errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("look up existing public edition: %w", err)
		}
		if workID == "" {
			w, err := db.CreatePublicEdition(ctx, cfg.owner, p.ed.Title, p.data)
			if err != nil {
				return fmt.Errorf("import public edition: %w", err)
			}
			workID = w.ID
		}
		entry = ledgerEntry{EditionID: p.ed.ID, SHA256: p.sha256, Title: p.ed.Title, Provenance: p.ed.Provenance, Owner: cfg.owner}
		entry.WorkID = workID
		entry.UpdatedAt = now
		p.entry = entry
		led.put(entry)
		if err := led.save(); err != nil {
			return fmt.Errorf("save corpus ledger: %w", err)
		}
		fmt.Fprintf(stdout(cfg), "edition=%s %s work_id=%s sha256=%s provenance=%q\n", p.ed.ID, verb, workID, p.sha256, p.ed.Provenance)
	} else {
		fmt.Fprintf(stdout(cfg), "edition=%s imported work_id=%s sha256=%s provenance=%q (already imported, skipped)\n", p.ed.ID, entry.WorkID, p.sha256, p.ed.Provenance)
	}
	// IndexWork is idempotent (a retry never deletes referenced
	// rows), so this also heals a run interrupted between import
	// and indexing. -reindex is the deliberate exception: it
	// replaces the stored index even when one already exists.
	if cfg.reindex {
		d, err := db.ReindexWork(ctx, cfg.owner, entry.WorkID)
		if err != nil {
			p.entry = entry
			led.put(entry)
			return fmt.Errorf("reindex public edition %s: %w", entry.WorkID, err)
		}
		fmt.Fprintf(stdout(cfg), "edition=%s reindexed work_id=%s volumes=%d chapters=%d (its atlas stages must be rebuilt)\n", p.ed.ID, entry.WorkID, len(d.Volumes), len(d.Chapters))
	} else if _, err := db.IndexWork(ctx, cfg.owner, entry.WorkID); err != nil {
		p.entry = entry
		led.put(entry)
		return fmt.Errorf("index public edition %s: %w", entry.WorkID, err)
	}
	p.entry = entry

	if !cfg.precompute {
		entry.UpdatedAt = now
		p.entry = entry
		led.put(entry)
		return nil
	}

	// Precompute: skip when the ledger says done and the stored
	// analysis still carries a committed stage (checked before the
	// budget gate above; the gate itself ran before import).
	if alreadyPrecomputed {
		fmt.Fprintf(stdout(cfg), "edition=%s precomputed analysis_id=%s (already precomputed, skipped)\n", p.ed.ID, entry.AnalysisID)
		entry.UpdatedAt = now
		p.entry = entry
		led.put(entry)
		return nil
	}

	sessionID := entry.SessionID
	if sessionID == "" {
		id, err := db.CreateSession(ctx, cfg.owner, entry.WorkID)
		if err != nil {
			return fmt.Errorf("create precompute session: %w", err)
		}
		sessionID = id
		entry.SessionID = id
	}
	analysisID := entry.AnalysisID
	if analysisID == "" {
		id, err := db.CreateAnalysis(ctx, cfg.owner, entry.WorkID)
		if err != nil {
			return fmt.Errorf("create precompute analysis: %w", err)
		}
		analysisID = id
		entry.AnalysisID = id
	}
	p.entry = entry
	led.put(entry)
	if err := led.save(); err != nil {
		return fmt.Errorf("save corpus ledger: %w", err)
	}

	res, err := precomputeOverview(ctx, db, cfg, p, sessionID, analysisID)
	if err != nil {
		entry.PrecomputeError = err.Error()
		entry.UpdatedAt = now
		p.entry = entry
		led.put(entry)
		return err
	}
	entry.Precomputed = true
	entry.PrecomputeError = ""
	entry.ProviderMode = providerMode(cfg)
	entry.Characters = len(res.Overview.Characters)
	entry.Revision = res.Revision
	entry.UpdatedAt = now
	p.entry = entry
	led.put(entry)
	fmt.Fprintf(stdout(cfg), "edition=%s precomputed analysis_id=%s revision=%d characters=%d cache_hit=%v provider_mode=%s\n",
		p.ed.ID, analysisID, res.Revision, len(res.Overview.Characters), res.CacheHit, providerMode(cfg))
	return nil
}

func stdout(cfg execConfig) io.Writer { return cfg.stdout }
func providerMode(cfg execConfig) string {
	if cfg.fixture {
		return "fixture"
	}
	return "live"
}

func precomputeOverview(ctx context.Context, db *store.Store, cfg execConfig, p *planEdition, sessionID, analysisID string) (atlas.Result, error) {
	rates, err := cfg.card.store()
	if err != nil {
		return atlas.Result{}, err
	}
	provider := savant.Config{APIKey: "fixture"}
	if cfg.fixture {
		provider.Transport = fixtureTransportFor(p)
	} else {
		provider.APIKey = cfg.apiKey
	}
	admission, err := analysis.NewAdmission(db, analysis.AdmissionConfig{
		Provider:    provider,
		Rates:       rates,
		Slots:       1,
		PerMinute:   600,
		RateRetries: 3,
		// The operator budget is the public daily pool ceiling for
		// this run: ReserveCharge refuses (ErrOverBudget) before
		// dispatch once today's settled+held charges reach it.
		Limits: store.Limits{Public: cost.Price(cfg.budgetNanos)},
	})
	if err != nil {
		return atlas.Result{}, err
	}
	cache, err := analysis.OpenCache(ctx, db)
	if err != nil {
		return atlas.Result{}, err
	}
	stages := analysis.NewStages(db, admission, cache, nil)
	svc := atlas.New(db, stages, reader.New(db))
	return svc.Run(ctx, cfg.owner, analysisID, sessionID)
}

// fixtureTransportFor mirrors the app's fixture mode: the deterministic
// e2e fixture provider. Only the-bell-book carries a story spec, so
// fixture precompute of other editions produces the empty candidate
// the atlas layer rejects (a visible failed stage, never invented data).
func fixtureTransportFor(p *planEdition) *e2e.FixtureProvider {
	if p.ed.ID == "the-bell-book" {
		return e2e.NewFixtureProvider(e2e.BellBookSpec(string(p.data)))
	}
	return e2e.NewFixtureProvider()
}

// loadPlans reads and validates the manifest exactly as corpus.Load
// does for verified entries (same structural rules), plus SHA-256
// verification of the local file bytes. Unverified entries are
// skipped unless explicitly selected, in which case loading fails:
// precompute/import only ever touch verified editions.
func loadPlans(root string, only []string, card ratesCard, priced bool) ([]planEdition, error) {
	rootFS := os.DirFS(root)
	raw, err := fs.ReadFile(rootFS, "corpus/manifest.json")
	if err != nil {
		return nil, err
	}
	var editions []corpus.Edition
	if err := json.Unmarshal(raw, &editions); err != nil {
		return nil, fmt.Errorf("corpus manifest: %w", err)
	}
	want := map[string]bool{}
	for _, id := range only {
		want[id] = true
	}
	seen := map[string]bool{}
	var plans []planEdition
	for _, e := range editions {
		if seen[e.ID] {
			return nil, fmt.Errorf("duplicate corpus ID %q", e.ID)
		}
		seen[e.ID] = true
		if !want[e.ID] && len(want) > 0 {
			continue
		}
		if !e.Verified {
			if want[e.ID] {
				return nil, fmt.Errorf("edition %q is not verified in corpus/manifest.json: refusing to import or precompute an unverified edition", e.ID)
			}
			continue // skipped in the all-editions plan; reported by corpus.Load's rules
		}
		if e.ID == "" || e.Path != "testdata/stories/"+e.ID+".txt" || e.Provenance == "" || e.Edition == "" || e.Rights == "" || e.PermittedUse == "" {
			return nil, fmt.Errorf("invalid corpus entry %q", e.ID)
		}
		data, err := fs.ReadFile(rootFS, e.Path)
		if err != nil {
			return nil, err
		}
		sum := fmt.Sprintf("%x", sha256.Sum256(data))
		if sum != e.SHA256 {
			return nil, fmt.Errorf("%s: SHA-256 mismatch: got %s, want %s (refusing to import unverified bytes)", e.Path, sum, e.SHA256)
		}
		p := planEdition{ed: e, data: data, sha256: sum, priced: priced, free: priced && card.free}
		p.budget, p.estimateErr = savant.Estimate(savant.Request{
			Instructions:    prompts.Overview,
			Edition:         sum,
			Source:          string(data),
			Task:            overviewEstimateTask(e),
			CacheKey:        cacheKeyFor(e.ID),
			MaxOutputTokens: overviewOutputTokens,
			Schema:          atlas.OverviewSchema(),
		})
		if p.estimateErr == nil && priced {
			p.upperNanos = upperBoundNanos(p.budget, card)
		}
		plans = append(plans, p)
	}
	for id := range want {
		found := false
		for _, e := range editions {
			if e.ID == id {
				found = true
			}
		}
		if !found {
			return nil, fmt.Errorf("unknown edition %q (not in corpus/manifest.json)", id)
		}
	}
	return plans, nil
}

func overviewEstimateTask(e corpus.Edition) string {
	chapters := len(e.ChapterStarts)
	if chapters < 1 {
		chapters = 1
	}
	return fmt.Sprintf("%s\nrange:1-%d\nregistry:%s", overviewTaskText, chapters, analysis.RegistryHashOf(nil))
}

func cacheKeyFor(id string) string {
	key := "corpus-" + id
	if len(key) > 64 {
		sum := sha256.Sum256([]byte(id))
		return fmt.Sprintf("corpus-%x", sum[:24])
	}
	return key
}
