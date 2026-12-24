package analysis

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	keelcache "github.com/nrynss/keel/cache"
	cachesql "github.com/nrynss/keel/cache/sqlitestore"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

// StageKeyVersion versions the cache key format. Bump it when a field's
// meaning changes; old entries then read as misses.
const StageKeyVersion = 1

// StageKeyParts is hashed into a Keel cache key. Every field that can
// change the validated output belongs here, so two requests share a key
// only when they must share an output: never across owners or reader
// limits with private data.
type StageKeyParts struct {
	V             int    `json:"v"`
	OwnerScope    string `json:"owner_scope"` // owner id, or "public" for a whole-work public edition
	WorkID        string `json:"work_id"`
	EditionHash   string `json:"edition_hash"`
	SourceHash    string `json:"source_hash"`
	Model         string `json:"model"`
	Stage         string `json:"stage"`
	StageVersion  string `json:"stage_version"`
	PromptVersion string `json:"prompt_version"`
	SchemaName    string `json:"schema_name"`
	SchemaHash    string `json:"schema_hash"`
	RangeLo       int    `json:"range_lo"`
	RangeHi       int    `json:"range_hi"`
	Through       int    `json:"through"` // reader limit; 0 is the whole work
	RegistryHash  string `json:"registry_hash"`
}

// StageCacheKey hashes parts with Keel's canonical key. Required fields
// must be set, including a prompt version and a registry hash: an empty
// registry is hashed as such by the caller (see RegistryHashOf), never
// left blank, so a missing dimension cannot silently alias two stages.
func StageCacheKey(p StageKeyParts) (string, error) {
	if strings.TrimSpace(p.OwnerScope) == "" || strings.TrimSpace(p.WorkID) == "" ||
		strings.TrimSpace(p.EditionHash) == "" || strings.TrimSpace(p.SourceHash) == "" ||
		strings.TrimSpace(p.Model) == "" || strings.TrimSpace(p.Stage) == "" ||
		strings.TrimSpace(p.PromptVersion) == "" || strings.TrimSpace(p.RegistryHash) == "" ||
		strings.TrimSpace(p.SchemaHash) == "" || p.RangeLo < 0 || p.RangeHi < p.RangeLo || p.Through < 0 {
		return "", store.ErrInvalid
	}
	p.V = StageKeyVersion
	return keelcache.Key(p)
}

// OwnerScopeFor resolves cache sharing scope. A whole-work extraction
// from a public edition may be shared between readers; anything limited
// or private is namespaced by its owner, so private output can never be
// served to another owner or across reader limits.
func OwnerScopeFor(public bool, owner string, through int) string {
	if public && through == 0 {
		return "public"
	}
	return owner
}

// SchemaHashOf hashes a schema's name and definition.
func SchemaHashOf(s *savant.Schema) string {
	if s == nil {
		return ""
	}
	h := sha256.New()
	h.Write([]byte(s.Name))
	h.Write([]byte{0})
	h.Write(s.Definition)
	return hex.EncodeToString(h.Sum(nil))
}

// RegistryHashOf hashes canonical registry bytes. Pass an empty slice
// for a stage that runs before any registry exists.
func RegistryHashOf(registry []byte) string {
	sum := sha256.Sum256(registry)
	return hex.EncodeToString(sum[:])
}

// SourceHashOf hashes the exact allowed input prefix a stage sends.
func SourceHashOf(source string) string {
	sum := sha256.Sum256([]byte(source))
	return hex.EncodeToString(sum[:])
}

// stageCacheMaxAge keeps validated stage results for good. The key covers
// everything that can change an output, and erasure invalidates entries
// explicitly, so age alone never makes one stale. Keel's default of seven
// days would send the next new reader of a public book back to the
// provider: the maker only reloads a committed row of its own analysis,
// and every new reader has a new analysis.
const stageCacheMaxAge = 100 * 365 * 24 * time.Hour

// OpenCache builds the durable Keel cache over the store's database.
// Entries do not expire by age in practice (stageCacheMaxAge). Refusals
// keep Keel's default lifetime.
func OpenCache(ctx context.Context, db *store.Store) (*keelcache.Cache, error) {
	cs, err := cachesql.Open(ctx, cachesql.Config{DB: db.DB()})
	if err != nil {
		return nil, err
	}
	return keelcache.New(keelcache.Config{Store: cs, MaxAge: stageCacheMaxAge})
}
