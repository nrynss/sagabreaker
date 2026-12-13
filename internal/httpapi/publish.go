package httpapi

import (
	"fmt"
	"mime"
	"net/http"
	"strings"

	"github.com/nrynss/sagabreaker/internal/store"
)

// Operator publish (T9.2): an operator — a signed-in account whose
// email is on the server-side SAGABREAKER_OPERATOR_EMAILS allowlist —
// can mark their own uploaded work public. Publishing is deliberately
// narrower than every other works route:
//
//   - the caller must resolve to an ACCOUNT session (the
//     __Host-saga_account cookie). An anonymous saga_reader owner
//     never qualifies, passcode or not: the passcode gate is shared
//     reader infrastructure, not an identity, and publish needs an
//     identity the allowlist can name. An anonymous book becomes
//     publishable once its owner signs in from this browser, because
//     sign-in migration (T9.1) moves the work to the account;
//   - the work must be owned by exactly that account id —
//     store.PublishWork enforces owner == accountID in its write
//     transaction;
//   - every refusal — signed out, non-operator, foreign/missing
//     work, erasing work — is the same shared 404, indistinguishable
//     from the other work routes, so the endpoint reveals neither
//     the allowlist nor a work's existence.
//
// Publishing sets works.public=1 only. It does not share the
// publisher's analyses or sessions: other readers open the now-public
// work and provision their own analyses on it (T8.2). Afterwards the
// work erases exactly like a corpus-imported public edition: the
// publisher's own DELETE removes only their footprint and preserves
// the edition (and blob) for everyone else.

const operatorEnv = "SAGABREAKER_OPERATOR_EMAILS"

// ParseOperatorEmails parses the comma-separated
// SAGABREAKER_OPERATOR_EMAILS value into a set of canonical
// addresses (trimmed, NFC-normalised, wholly lower-cased — the same
// canonical form account ids derive from, so any casing of an entry
// or of the signed-in address matches). Empty entries (a trailing
// comma, an empty value) are skipped: empty/unset means nobody is an
// operator. A malformed non-empty entry is a startup error, so a
// typo fails loudly instead of silently disabling publish.
func ParseOperatorEmails(raw string) (map[string]bool, error) {
	operators := map[string]bool{}
	for _, entry := range strings.Split(raw, ",") {
		if strings.TrimSpace(entry) == "" {
			continue
		}
		normalized, err := normalizeAddress(entry)
		if err != nil {
			return nil, fmt.Errorf("%s has an invalid email address", operatorEnv)
		}
		operators[canonicalAddress(normalized)] = true
	}
	return operators, nil
}

// IsOperatorEmail reports whether email — as stored for an account —
// is on this service's operator allowlist. Comparison is canonical
// (see ParseOperatorEmails). A nil service or an empty allowlist is
// never an operator.
func (a *AuthService) IsOperatorEmail(email string) bool {
	if a == nil || len(a.operators) == 0 || strings.TrimSpace(email) == "" {
		return false
	}
	normalized, err := normalizeAddress(email)
	if err != nil {
		return false
	}
	return a.operators[canonicalAddress(normalized)]
}

// operatorAccount resolves the request to an operator account: a
// valid account session whose email is allowlisted. Anonymous
// sessions, known non-operator accounts and unknown/expired sessions
// all report not-ok — callers answer the shared 404 for every one.
func (a *AuthService) operatorAccount(r *http.Request) (accountID string, ok bool) {
	if a == nil {
		return "", false
	}
	accountID, email, signedIn := a.accountFromRequest(r)
	if !signedIn || !a.IsOperatorEmail(email) {
		return "", false
	}
	return accountID, true
}

type publishResponse struct {
	Public bool `json:"public"`
	// Already reports the work was public before this call (the
	// idempotent repeat case still answers 200).
	Already bool   `json:"already"`
	WorkID  string `json:"work_id"`
}

// publish handles POST /works/{work}/publish. The body may be empty
// or an empty JSON object; anything else is invalid. Success is
// 200 {public:true, already:bool, work_id} — there is no audit
// table, so this receipt is the publisher's record. Every
// authorization/existence refusal is the shared 404 (see the file
// comment); storage failures keep their ordinary mapping.
func (a *api) publish(w http.ResponseWriter, r *http.Request) {
	raw, err := readBody(w, r, 32<<10)
	if err != nil {
		fail(w, err)
		return
	}
	if len(raw) > 0 {
		kind, params, merr := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if merr != nil || kind != "application/json" || !validCharset(params) || r.Header.Get("Content-Encoding") != "" {
			fail(w, invalid)
			return
		}
		var in struct{}
		if decode(raw, &in) != nil {
			fail(w, invalid)
			return
		}
	}
	accountID, ok := a.auth.operatorAccount(r)
	if !ok {
		fail(w, store.ErrNotFound)
		return
	}
	already, err := a.db.PublishWork(r.Context(), accountID, r.PathValue("work"))
	if err != nil {
		fail(w, err)
		return
	}
	_ = respond(w, http.StatusOK, publishResponse{Public: true, Already: already, WorkID: r.PathValue("work")})
}
