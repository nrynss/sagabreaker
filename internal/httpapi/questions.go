package httpapi

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"mime"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/nrynss/keel/gate"
	"github.com/nrynss/keel/stream"
	"github.com/nrynss/keel/wire"
	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/store"
)

// QuestionAPI owns generation lifetimes independently of POST and SSE requests.
type QuestionAPI struct {
	db        *store.Store
	reader    *reader.Reader
	questions *reader.Questions
	broker    *stream.Broker
	enabled   bool
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	running   map[string]context.CancelFunc
	wg        sync.WaitGroup
	// atlas is the scoped atlas API registered on the same mux by
	// RegisterReader; its detail promoter lifetime closes with this
	// API so existing wiring (app.Service) needs no second handle.
	atlas *AtlasAPI
	// auth is the email sign-in service (T9.1) shared with the works
	// surface; its account sessions satisfy the paid-route gate.
	auth *AuthService
}

// RegisterReader shares the scope cancellation registry with the work routes.
// A disabled provider still permits reads of stored answers.
func RegisterReader(mux *http.ServeMux, db *store.Store, admission *analysis.Admission, passcode string) (*QuestionAPI, error) {
	return RegisterReaderWithAuth(mux, db, admission, passcode, nil)
}

// RegisterReaderWithAuth is RegisterReader plus the email sign-in
// configuration (T9.1). A nil email config disables email sign-in:
// /auth/session reports email_enabled:false and /auth/email/start
// answers the generic 200 without sending. Account sessions created
// while email was enabled still resolve and still satisfy the paid
// gate (via protectPaid).
func RegisterReaderWithAuth(mux *http.ServeMux, db *store.Store, admission *analysis.Admission, passcode string, emailCfg *EmailConfig) (*QuestionAPI, error) {
	return RegisterReaderWithAuthAndOperators(mux, db, admission, passcode, emailCfg, nil)
}

// RegisterReaderWithAuthAndOperators is RegisterReaderWithAuth plus
// the operator allowlist for publish (T9.2, canonical addresses from
// ParseOperatorEmails). A nil/empty set means nobody is an operator:
// POST /works/{work}/publish then refuses everyone with the shared
// 404 and /auth/session reports operator:false.
func RegisterReaderWithAuthAndOperators(mux *http.ServeMux, db *store.Store, admission *analysis.Admission, passcode string, emailCfg *EmailConfig, operators map[string]bool) (*QuestionAPI, error) {
	g, err := gate.New(gate.Config{Passcode: passcode, TrustedProxies: []netip.Prefix{}})
	if err != nil {
		return nil, err
	}
	auth, err := NewAuthServiceWithOperators(db, emailCfg, operators)
	if err != nil {
		return nil, err
	}
	r := reader.New(db)
	h := &QuestionAPI{db: db, reader: r, questions: reader.NewQuestions(r, admission), enabled: admission != nil, broker: stream.New(stream.Config{Buffer: 16, Replay: 1}), running: make(map[string]context.CancelFunc), auth: auth}
	create, err := protectPaid(auth, db, passcode, g, gate.Rule{Name: "questions", PerClient: gate.Limit{Burst: 8, Every: 5 * time.Second}, Global: gate.Limit{Burst: 24, Every: time.Second}}, http.HandlerFunc(h.create))
	if err != nil {
		return nil, err
	}
	if err := db.FailInterruptedQuestions(context.Background()); err != nil {
		return nil, err
	}
	// Atlas reads are always available over stored projections; the
	// gated detail POST needs the shared admission stages. Building
	// them here keeps app wiring to this one registration call. One
	// Stages coordinator (one Cache, one job Runner) is shared by the
	// atlas detail promoter, the recap service and the eraser: the
	// eraser invalidates cache keys on that same Cache instance (the
	// Keel invalidation guarantee covers one instance -- see
	// reader/erase.go) and cancels stage jobs on that same Runner.
	// The cache and runner open even with admission disabled so
	// DELETE /works/{work} can still invalidate durable entries and
	// resume persisted erasures.
	cache, err := analysis.OpenCache(context.Background(), db)
	if err != nil {
		return nil, err
	}
	runner, keelEraser, err := reader.OpenEraseRunner(context.Background(), db, stream.New(stream.Config{}), 4, cache)
	if err != nil {
		return nil, err
	}
	var stages *analysis.Stages
	if admission != nil {
		stages = analysis.NewStages(db, admission, cache, runner)
	}
	atlasAPI, atlasCreate, err := newAtlasAPI(db, r, admission, g, stages, auth, passcode)
	if err != nil {
		return nil, err
	}
	h.atlas = atlasAPI
	// Recap (T5.3): its route must exist for the web client to fetch
	// or generate a stored recap over HTTP; generation is a gated,
	// synchronous paid POST whose replay is served from the durable
	// stage row with no provider call (see recap.go).
	recapAPI, recapCreate, err := newRecapAPI(db, r, admission, g, stages, atlasAPI.atlas, auth, passcode)
	if err != nil {
		return nil, err
	}
	eraser := reader.NewEraser(reader.EraseConfig{
		Store: db, Reader: r, Cache: cache, Runner: runner, Keel: keelEraser, Detail: atlasAPI.detail,
	})
	h.ctx, h.cancel = context.WithCancel(context.Background())
	a := &api{db: db, reader: r, eraser: eraser, auth: auth}
	a.register(mux, h, create, atlasAPI, atlasCreate, recapAPI, recapCreate)
	// Restart resume (T6.1): replay every persisted incomplete
	// erasure before serving. Access to those footprints has stayed
	// revoked since their BeginErase committed; a failure here is
	// returned rather than serving a half-erased library as healthy.
	if err := eraser.ResumeIncomplete(context.Background()); err != nil {
		atlasAPI.Close()
		return nil, err
	}
	return h, nil
}

func (h *QuestionAPI) Close() {
	h.mu.Lock()
	h.cancel()
	h.mu.Unlock()
	h.wg.Wait()
	if h.atlas != nil {
		h.atlas.Close()
	}
}

func (h *QuestionAPI) create(w http.ResponseWriter, r *http.Request) {
	if !h.enabled {
		_ = wire.WriteError(w, 503, "disabled", "Questions are disabled.", nil)
		return
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || strings.TrimSpace(keys[0]) == "" || len(keys[0]) > 256 {
		fail(w, invalid)
		return
	}
	kind, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" || !validCharset(params) || r.Header.Get("Content-Encoding") != "" {
		_ = wire.WriteError(w, 415, "unsupported", "Send a UTF-8 JSON question.", nil)
		return
	}
	raw, err := readBody(w, r, 32<<10)
	if err != nil {
		fail(w, err)
		return
	}
	var in store.QuestionInput
	if json.Unmarshal(raw, &in, json.RejectUnknownMembers(true), json.MatchCaseInsensitiveNames(true)) != nil || in.WorkID != "" && in.WorkID != r.PathValue("work") || in.SessionID == "" || in.ScopeRevision < 1 {
		fail(w, invalid)
		return
	}
	in.WorkID = r.PathValue("work")
	who, err := owner(h.auth, w, r)
	if err != nil {
		fail(w, err)
		return
	}
	record, err := h.submit(r.Context(), who, keys[0], in)
	if errors.Is(err, errBusy) {
		_ = wire.WriteError(w, 503, "busy", "Questions are temporarily unavailable.", nil)
		return
	}
	if errors.Is(err, store.ErrQuestionConflict) {
		_ = wire.WriteError(w, 409, "key_conflict", "This key already identifies a different question.", nil)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Location", "/questions/"+record.ID)
	_ = respond(w, http.StatusAccepted, map[string]string{"id": record.ID})
}

var errBusy = errors.New("question queue unavailable")

// Register a worker before any duplicate POST can return the same ID. Keep
// the queue bound, shutdown and immediate stop requests under the same lock.
// The lock covers local creation only, never provider or stream I/O.
func (h *QuestionAPI) submit(ctx context.Context, who, key string, in store.QuestionInput) (store.Question, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctx.Err() != nil {
		return store.Question{}, errBusy
	}
	if len(h.running) >= 24 {
		existing, err := h.db.LookupQuestion(ctx, who, key, in)
		if err != nil || existing.ID != "" {
			return existing, err
		}
		return store.Question{}, errBusy
	}
	record, created, err := h.questions.Create(ctx, who, key, in)
	if err != nil || !created {
		return record, err
	}
	stop, cancel := context.WithCancel(h.ctx)
	h.running[record.ID] = cancel
	h.wg.Go(func() {
		defer func() {
			cancel()
			h.mu.Lock()
			delete(h.running, record.ID)
			h.mu.Unlock()
		}()
		h.run(stop, who, record.ID)
	})
	return record, nil
}

// Claim the durable row before honoring cancellation. Even an immediate stop
// then records a terminal revision through the reader's normal error path.
func (h *QuestionAPI) run(stop context.Context, who, ref string) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_ = h.questions.Run(ctx, who, ref, func(d store.QuestionDelta) {
		if d.Kind == "running" {
			context.AfterFunc(stop, cancel)
			if stop.Err() != nil {
				cancel()
			}
		}
		publish(h.broker, ref, d)
	})
}

func (h *QuestionAPI) get(w http.ResponseWriter, r *http.Request) (store.Question, string, error) {
	who, err := owner(h.auth, w, r)
	if err != nil {
		return store.Question{}, "", err
	}
	q, err := h.questions.Get(r.Context(), who, r.PathValue("id"))
	return q, who, err
}

func (h *QuestionAPI) snapshot(w http.ResponseWriter, r *http.Request) {
	q, _, err := h.get(w, r)
	if err != nil {
		fail(w, err)
		return
	}
	_ = respond(w, 200, q)
}

// Disconnecting a stream only unsubscribes. An explicit stop is idempotent
// and does not imply that the provider has waived the charge.
func (h *QuestionAPI) stop(w http.ResponseWriter, r *http.Request) {
	q, _, err := h.get(w, r)
	if err != nil {
		fail(w, err)
		return
	}
	h.mu.Lock()
	if cancel := h.running[q.ID]; cancel != nil {
		cancel()
	}
	h.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}
