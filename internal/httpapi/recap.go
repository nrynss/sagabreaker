package httpapi

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/nrynss/keel/gate"
	"github.com/nrynss/keel/wire"
	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/atlas"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

// RecapAPI serves the spoiler-safe Previously-on recap (T5.3). This
// route must exist because the web recap client has no other surface
// to fetch a stored recap or ask for one at the session's limit:
// generation is a gated, synchronous paid POST (Interactive priority
// through the one shared Stages coordinator, so a lost response or a
// retry replays the committed stage row with no provider call and
// reconnecting never re-POSTs), and GET is a stored-projection read
// that never reaches the provider. Like the atlas API, every handler
// derives (owner, session, through) from the authenticated cookie
// and the stored reading session — a through value in the query or
// body is an unknown field and rejected, never consulted.
type RecapAPI struct {
	db      *store.Store
	reader  *reader.Reader
	recap   *reader.RecapService
	enabled bool
	auth    *AuthService
}

// atlasRecapSource adapts the limit-keyed atlas.Service reads to the
// reader package's AtlasSource (reader cannot import atlas). Thread
// status comes from the per-limit detail overlay via ThreadDetail,
// so a thread resolved only after the caller's limit reads open.
type atlasRecapSource struct {
	svc *atlas.Service
}

func (a atlasRecapSource) Atlas(ctx context.Context, owner, analysisID string, through int) (reader.AtlasProjection, error) {
	if a.svc == nil {
		return reader.AtlasProjection{}, store.ErrInvalid
	}
	ov, err := a.svc.Get(ctx, owner, analysisID, through)
	if err != nil {
		return reader.AtlasProjection{}, err
	}
	proj := reader.AtlasProjection{Through: ov.Through}
	for _, c := range ov.Characters {
		aliases := make([]string, 0, len(c.Aliases))
		for _, alias := range c.Aliases {
			aliases = append(aliases, alias.Name)
		}
		proj.Characters = append(proj.Characters, reader.AtlasCharacter{
			ID: c.ID, Name: c.Name, Unresolved: c.Unresolved, Aliases: aliases,
			FirstChapter: c.FirstChapter, FirstEvidenceID: c.FirstEvidenceID, FirstPassage: c.FirstPassage,
		})
	}
	convertBeat := func(b atlas.StoryBeat) reader.AtlasBeat {
		return reader.AtlasBeat{
			ID: b.ID, Source: b.Source, Title: b.Title, Kind: b.Kind, Chapter: b.Chapter,
			RevealChapter: b.RevealChapter, CharacterIDs: b.CharacterIDs, ThreadIDs: b.ThreadIDs,
			EvidenceID: b.EvidenceID, Passage: b.Passage,
		}
	}
	// Overview beats arrive as atlas.Beat; detail beats as StoryBeat.
	for _, b := range ov.Beats {
		proj.Beats = append(proj.Beats, reader.AtlasBeat{
			ID: b.ID, Source: store.BeatSourceOverview, Title: b.Title, Kind: b.Kind, Chapter: b.Chapter,
			RevealChapter: b.RevealChapter, CharacterIDs: b.CharacterIDs, ThreadIDs: b.ThreadIDs,
			EvidenceID: b.EvidenceID, Passage: b.Passage,
		})
	}
	detail, derr := a.svc.ListDetail(ctx, owner, analysisID, through)
	if derr != nil && !errors.Is(derr, store.ErrNotFound) {
		return reader.AtlasProjection{}, derr
	}
	for _, b := range detail {
		proj.DetailBeats = append(proj.DetailBeats, convertBeat(b))
	}
	for _, t := range ov.Threads {
		th := reader.AtlasThread{
			ID: t.ID, Title: t.Title, Chapter: t.Chapter, EvidenceID: t.EvidenceID, Passage: t.Passage,
			Status: string(atlas.ThreadOpen),
		}
		if tv, terr := a.svc.ThreadDetail(ctx, owner, analysisID, through, t.ID); terr == nil {
			th.Status = string(tv.Status)
			th.ResolvedChapter = tv.ResolvedChapter
			th.ResolutionEvidenceID = tv.ResolutionEvidenceID
			th.ResolutionPassage = tv.ResolutionPassage
		} else if !errors.Is(terr, store.ErrNotFound) {
			return reader.AtlasProjection{}, terr
		}
		proj.Threads = append(proj.Threads, th)
	}
	return proj, nil
}

// newRecapAPI builds the recap service over the shared Stages
// coordinator. When admission is nil generation is disabled (POST
// answers 503) while GET still serves stored recaps. The gated
// create handler is returned for registration beside the other
// paid-POST gates.
func newRecapAPI(db *store.Store, rd *reader.Reader, admission *analysis.Admission, g *gate.Gate, stages *analysis.Stages, atlasSvc *atlas.Service, auth *AuthService, passcode string) (*RecapAPI, http.Handler, error) {
	var stagesArg *analysis.Stages
	if admission != nil {
		stagesArg = stages
	}
	var src reader.AtlasSource
	if atlasSvc != nil {
		src = atlasRecapSource{atlasSvc}
	}
	a := &RecapAPI{db: db, reader: rd, recap: reader.NewRecapService(rd, stagesArg, admission, src), enabled: admission != nil, auth: auth}
	if g == nil {
		return a, http.HandlerFunc(a.create), nil
	}
	create, err := protectReplayOrPaid(auth, db, passcode, g, gate.Rule{Name: "recap", PerClient: gate.Limit{Burst: 8, Every: 5 * time.Second}, Global: gate.Limit{Burst: 24, Every: time.Second}}, http.HandlerFunc(a.create), a.recapReplayable, http.HandlerFunc(a.replayCommittedRecap))
	if err != nil {
		return nil, nil, err
	}
	return a, create, nil
}

const recapSessionBase = "/works/{work}/sessions/{session}/recap"

func (a *RecapAPI) registerRoutes(routes *http.ServeMux, create http.Handler) {
	if a == nil {
		return
	}
	routes.HandleFunc("GET "+recapSessionBase, a.snapshot)
	if create != nil {
		routes.Handle("POST "+recapSessionBase, create)
	}
}

// sessionScope mirrors the atlas handler: owner and current reading
// scope come from the authenticated cookie and the stored session;
// the work path segment must name the session's work. No through is
// ever read from the request.
func (a *RecapAPI) sessionScope(w http.ResponseWriter, r *http.Request) (string, store.ReadingScope, bool) {
	who, err := owner(a.auth, w, r)
	if err != nil {
		fail(w, err)
		return "", store.ReadingScope{}, false
	}
	scope, err := a.db.Scope(r.Context(), who, r.PathValue("session"))
	if err != nil {
		fail(w, err)
		return "", store.ReadingScope{}, false
	}
	if scope.WorkID != r.PathValue("work") {
		fail(w, store.ErrNotFound)
		return "", store.ReadingScope{}, false
	}
	return who, scope, true
}

func (a *RecapAPI) analysisSnapshot(w http.ResponseWriter, r *http.Request, who string, scope store.ReadingScope, analysisID string) bool {
	if strings.TrimSpace(analysisID) == "" {
		fail(w, invalid)
		return false
	}
	snap, err := a.db.Snapshot(r.Context(), who, analysisID)
	if err != nil {
		fail(w, err)
		return false
	}
	if snap.WorkID != scope.WorkID {
		fail(w, store.ErrNotFound)
		return false
	}
	return true
}

// snapshot returns the stored recap at the session's current limit,
// or 404 when none has been generated (or validated) for that scope.
func (a *RecapAPI) snapshot(w http.ResponseWriter, r *http.Request) {
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	analysisID := r.URL.Query().Get("analysis_id")
	if !a.analysisSnapshot(w, r, who, scope, analysisID) {
		return
	}
	recap, err := a.recap.Get(r.Context(), who, analysisID, scope.ID)
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, http.StatusOK, recap)
}

type recapCreateInput struct {
	AnalysisID    string `json:"analysis_id"`
	ScopeRevision int64  `json:"scope_revision"`
}

// committedRecapFor is the silent probe behind the zero-inference
// replay gate (T9.4): it re-derives owner/scope from peeked cookies
// (never minting, never writing) and reports the stored recap when
// one is already committed and readable at this scope. The request
// body is restored for whichever handler ultimately serves it. Any
// mismatch — no committed recap, stale revision, foreign analysis,
// unparseable body — is simply "not replayable" and the gated
// create path answers with its usual errors.
func (a *RecapAPI) committedRecapFor(r *http.Request) (reader.Recap, bool) {
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || strings.TrimSpace(keys[0]) == "" || len(keys[0]) > 256 {
		return reader.Recap{}, false
	}
	kind, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" || !validCharset(params) || r.Header.Get("Content-Encoding") != "" {
		return reader.Recap{}, false
	}
	raw := readAndRestoreBody(r)
	if len(raw) == 0 || len(raw) > 32<<10 {
		return reader.Recap{}, false
	}
	var in recapCreateInput
	if decode(raw, &in) != nil || in.ScopeRevision < 1 {
		return reader.Recap{}, false
	}
	who := peekOwner(a.auth, r)
	if who == "" {
		return reader.Recap{}, false
	}
	scope, err := a.db.Scope(r.Context(), who, r.PathValue("session"))
	if err != nil || scope.WorkID != r.PathValue("work") || scope.Revision != in.ScopeRevision {
		return reader.Recap{}, false
	}
	snap, err := a.db.Snapshot(r.Context(), who, in.AnalysisID)
	if err != nil || snap.WorkID != scope.WorkID {
		return reader.Recap{}, false
	}
	recap, err := a.recap.Get(r.Context(), who, in.AnalysisID, scope.ID)
	if err != nil {
		return reader.Recap{}, false
	}
	return recap, true
}

func (a *RecapAPI) recapReplayable(r *http.Request) bool {
	_, ok := a.committedRecapFor(r)
	return ok
}

// replayCommittedRecap serves the committed recap (200, Δ0) through
// the limiter-only branch. The probe already passed before the
// gate dispatched here; a failure on re-check (an erasure racing
// the probe) answers the same 503 unavailable shape create uses.
func (a *RecapAPI) replayCommittedRecap(w http.ResponseWriter, r *http.Request) {
	recap, ok := a.committedRecapFor(r)
	if !ok {
		_ = wire.WriteError(w, 503, "unavailable", "The recap could not be prepared from the visible text.", nil)
		return
	}
	respond(w, http.StatusOK, recap)
}

// create generates (or replays) the recap at the session's current
// limit. The Idempotency-Key is required like every paid POST; the
// generation itself is synchronous and durable through the stage
// row, so a retry with the same key and payload returns the same
// recap with no provider call, and a key reused with a different
// payload is rejected through the scope-revision binding. Limitation:
// a slow provider holds this response open (the server sets no write
// timeout); clients show their loading state meanwhile.
func (a *RecapAPI) create(w http.ResponseWriter, r *http.Request) {
	if !a.enabled {
		_ = wire.WriteError(w, 503, "disabled", "Recaps are disabled.", nil)
		return
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || strings.TrimSpace(keys[0]) == "" || len(keys[0]) > 256 {
		fail(w, invalid)
		return
	}
	kind, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" || !validCharset(params) || r.Header.Get("Content-Encoding") != "" {
		_ = wire.WriteError(w, 415, "unsupported", "Send a UTF-8 JSON recap request.", nil)
		return
	}
	raw, err := readBody(w, r, 32<<10)
	if err != nil {
		fail(w, err)
		return
	}
	var in recapCreateInput
	if decode(raw, &in) != nil || in.ScopeRevision < 1 {
		fail(w, invalid)
		return
	}
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	if scope.Revision != in.ScopeRevision {
		fail(w, store.ErrStaleScope)
		return
	}
	if !a.analysisSnapshot(w, r, who, scope, in.AnalysisID) {
		return
	}
	// Run generation under a detached, bounded context: a client
	// disconnect must not abort a paid generation mid-flight (the
	// committed stage row then makes any retry a free replay).
	// The cap covers the worst-case mixed generation, whose
	// provider calls run sequentially: the projection stage is
	// bounded by the Stages default of 3 total attempts, and the
	// scoped-Q&A fill dispatches at most 3 sequential calls — up to
	// 6 calls × savant's 15-minute per-attempt timeout = 90m.
	// Writing the response after a disconnect is the existing
	// guarded pattern: writes to a closed connection simply fail
	// and are ignored by respond.
	genCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 90*time.Minute)
	defer cancel()
	res, err := a.recap.Generate(genCtx, who, in.AnalysisID, scope.ID, keys[0])
	if err != nil {
		switch {
		case errors.Is(err, reader.ErrKeyConflict):
			_ = wire.WriteError(w, 409, "key_conflict", "This key already identifies a different recap request.", nil)
		case errors.Is(err, savant.ErrOutput), errors.Is(err, savant.ErrIncomplete),
			errors.Is(err, analysis.ErrUncertain), errors.Is(err, reader.ErrInvalidCandidate):
			_ = wire.WriteError(w, 503, "unavailable", "The recap could not be prepared from the visible text.", nil)
		default:
			fail(w, err)
		}
		return
	}
	respond(w, http.StatusOK, res.Recap)
}
