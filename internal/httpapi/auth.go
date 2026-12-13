package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/nrynss/keel/gate"
	"github.com/nrynss/keel/id"
	"github.com/nrynss/keel/wire"
	"github.com/nrynss/sagabreaker/internal/store"
	"golang.org/x/text/unicode/norm"
)

// Email sign-in (T9.1), following the Keystone pattern
// (~/work/keystone/src/mcp/auth/email.rs): a 6-digit code is emailed
// through Resend, hashed at rest bound to the sign-in flow's
// saga_reader cookie, single-use, expiring after 10 minutes and
// burned after 5 wrong attempts. Every accepted start request writes
// the flow's pending code and answers the same generic 200 — a
// suppressed send (rate limit, email disabled) stores a random
// unmatchable hash instead — and the email itself goes out in the
// background, so neither the response nor its timing reveals whether
// an address has an account, is rate-limited, or got an email at all.
// A correct code establishes an account session (30 days), migrating
// the anonymous footprint of this browser to the account.
//
// The sender is Resend on the same verified domain Keystone uses
// (sign-in@send.nryn.dev). The free Resend quota is shared between
// the two services, hence the conservative server-wide daily cap
// (50/day by default, in memory like Keystone's DailyCount: a restart
// resets it).
const (
	// __Host- cookies (Secure + Path=/ always): the prefix makes the
	// browser reject the cookie from a subdomain takeover or a
	// non-secure origin. Legacy unprefixed names are still read as a
	// fallback for continuity and cleared on rotation/logout.
	accountCookie       = "__Host-saga_account"
	legacyAccountCookie = "saga_account"
	defaultFrom         = "Sagabreaker <sign-in@send.nryn.dev>"
	defaultAPIBase      = "https://api.resend.com"
	maxAddress          = 254
	sendTimeout         = 15 * time.Second
	codeTTLDefault      = 10 * time.Minute
	maxCodeAttempts     = 5
	sessionTTLDef       = 30 * 24 * time.Hour
	addrLimitDef        = 3  // sends per address per hour
	ipLimitDef          = 20 // starts per client IP per hour
	verifyLimitDef      = 20 // verify attempts per client IP per hour
	globalLimitDef      = 50 // sends per UTC day, server-wide
)

// EmailConfig is the Resend sign-in configuration: the API key (from
// the environment or a file, never the repository), the sender, and
// the API base URL (tests point it at a fake Resend). Zero-valued
// tunables take the defaults above. The zero EmailConfig is not
// "disabled" — pass a nil *EmailConfig for that; a non-nil config
// with an empty key behaves as disabled for sending (the generic
// start response still answers) but session/logout keep working.
type EmailConfig struct {
	APIKey  string
	From    string
	APIBase string

	// Tunables (zero = default). CodeTTL is also the expiry the
	// tests shorten; SessionTTL bounds account sessions.
	CodeTTL      time.Duration
	SessionTTL   time.Duration
	PerAddress   int
	PerIP        int
	VerifyPerIP  int
	GlobalPerDay int
	HTTPClient   *http.Client
	Now          func() time.Time
}

// String redacts the key, so a config can never leak it into a log.
func (c *EmailConfig) String() string {
	if c == nil {
		return "email:<disabled>"
	}
	return "email:<configured>"
}

func (c *EmailConfig) codeTTL() time.Duration {
	if c != nil && c.CodeTTL > 0 {
		return c.CodeTTL
	}
	return codeTTLDefault
}

func (c *EmailConfig) sessionTTL() time.Duration {
	if c != nil && c.SessionTTL > 0 {
		return c.SessionTTL
	}
	return sessionTTLDef
}

// EmailConfigFromEnv builds the sign-in configuration from
// SAGABREAKER_RESEND_API_KEY (or SAGABREAKER_RESEND_API_KEY_FILE,
// which, as in Keystone, wins when both are set: a container secret
// file beats an env value), SAGABREAKER_EMAIL_FROM (default
// `Sagabreaker <sign-in@send.nryn.dev>`) and SAGABREAKER_RESEND_API_BASE
// (default https://api.resend.com). It returns (nil, nil) when no key
// is configured: email sign-in is then disabled and the session
// endpoint reports email_enabled:false. An invalid sender or API base
// is a startup error even when disabled, so a typo'd sender fails
// loudly instead of silently changing behaviour once a key lands.
func EmailConfigFromEnv(getenv func(string) string) (*EmailConfig, error) {
	var key string
	if path := strings.TrimSpace(getenv("SAGABREAKER_RESEND_API_KEY_FILE")); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("cannot read the Resend API key file %s: %w", path, err)
		}
		key = strings.TrimSpace(string(raw))
		if key == "" {
			return nil, fmt.Errorf("the Resend API key file %s is empty", path)
		}
	} else {
		key = strings.TrimSpace(getenv("SAGABREAKER_RESEND_API_KEY"))
	}
	from := strings.TrimSpace(getenv("SAGABREAKER_EMAIL_FROM"))
	if from == "" {
		from = defaultFrom
	}
	if err := checkFrom(from); err != nil {
		return nil, err
	}
	base := strings.TrimSpace(getenv("SAGABREAKER_RESEND_API_BASE"))
	if base == "" {
		base = defaultAPIBase
	}
	if err := checkAPIBase(base); err != nil {
		return nil, err
	}
	if key == "" {
		return nil, nil
	}
	return &EmailConfig{APIKey: key, From: from, APIBase: base}, nil
}

func checkAPIBase(base string) error {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("SAGABREAKER_RESEND_API_BASE %q is not an http(s) URL", base)
	}
	return nil
}

// checkFrom validates a sender: an address, or `Name <address>`, on
// one line (Keystone's check_from). The error names the setting but
// never a secret.
func checkFrom(from string) error {
	var addr string
	if i := strings.LastIndex(from, "<"); i >= 0 && strings.HasSuffix(from, ">") {
		addr = from[i+1 : len(from)-1]
	} else if !strings.ContainsAny(from, "<>") {
		addr = from
	} else {
		return fmt.Errorf("email sender %q is not an address or Name <address>", from)
	}
	if strings.ContainsFunc(from, func(r rune) bool { return unicode.IsControl(r) }) {
		return fmt.Errorf("email sender %q is not an address or Name <address>", from)
	}
	if _, err := normalizeAddress(addr); err != nil {
		return fmt.Errorf("email sender %q is not an address or Name <address>", from)
	}
	return nil
}

// isFormatRune reports Unicode format characters (category Cf in
// Keystone's list): zero-width characters, bidi controls and marks,
// invisible operators and tags. They change how an address displays
// without changing what it looks like, so no address may carry one.
func isFormatRune(r rune) bool {
	switch {
	case r == 0x00AD,
		r >= 0x0600 && r <= 0x0605,
		r == 0x061C,
		r == 0x06DD,
		r == 0x070F,
		r >= 0x0890 && r <= 0x0891,
		r == 0x08E2,
		r == 0x180E,
		r >= 0x200B && r <= 0x200F,
		r >= 0x202A && r <= 0x202E,
		r >= 0x2060 && r <= 0x2064,
		r >= 0x2066 && r <= 0x206F,
		r == 0xFEFF,
		r >= 0xFFF9 && r <= 0xFFFB,
		r == 0x110BD,
		r == 0x110CD,
		r >= 0x13430 && r <= 0x1343F,
		r >= 0x1BCA0 && r <= 0x1BCA3,
		r >= 0x1D173 && r <= 0x1D17A,
		r == 0xE0001,
		r >= 0xE0020 && r <= 0xE007F:
		return true
	}
	return false
}

var errAddress = errors.New("enter an email address such as ann@school.edu")

// normalizeAddress trims, NFC-normalises and lower-cases the domain —
// the address a code is sent to. Anything that is not one
// `local@domain` of reasonable shape is refused: no spaces, controls,
// Unicode format characters or address-list punctuation; a domain of
// ASCII labels (at most 63 each, at least two). A non-ASCII domain is
// refused rather than converted: its xn-- form works everywhere.
func normalizeAddress(raw string) (string, error) {
	s := norm.NFC.String(strings.TrimSpace(raw))
	if s == "" || len(s) > maxAddress {
		return "", errAddress
	}
	at := strings.LastIndex(s, "@")
	if at < 0 {
		return "", errAddress
	}
	local, domain := s[:at], s[at+1:]
	forbidden := func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || isFormatRune(r) ||
			strings.ContainsRune(`<>()[]\,;:"@`, r)
	}
	if local == "" || len(local) > 64 || strings.ContainsFunc(local, forbidden) {
		return "", errAddress
	}
	if !isASCII(domain) {
		return "", errAddress
	}
	domain = strings.ToLower(domain)
	if len(domain) > 253 {
		return "", errAddress
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return "", errAddress
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return "", errAddress
		}
		for i := 0; i < len(l); i++ {
			c := l[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return "", errAddress
			}
		}
	}
	return local + "@" + domain, nil
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// canonicalAddress is the form addresses are compared in: wholly
// lower-cased. +tags are kept.
func canonicalAddress(normalized string) string {
	return strings.ToLower(normalized)
}

// accountIDFor derives the account id of a normalised address:
// `em-` plus the first 32 hex digits of the SHA-256 of its canonical
// (wholly lower-cased) form.
func accountIDFor(normalized string) string {
	sum := sha256.Sum256([]byte(canonicalAddress(normalized)))
	return "em-" + hex.EncodeToString(sum[:16])
}

// newEmailCode is a fresh 6-digit code, uniform (rejection sampling).
func newEmailCode() string {
	for {
		var b [4]byte
		if _, err := rand.Read(b[:]); err != nil {
			panic("the operating system's random source failed")
		}
		n := uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
		// 4 294 000 000 is the largest multiple of 1 000 000 below 2^32.
		if n < 4_294_000_000 {
			return fmt.Sprintf("%06d", n%1_000_000)
		}
	}
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("the operating system's random source failed")
	}
	return hex.EncodeToString(b)
}

// codeHash is what is stored for a code: SHA-256 over the code and the
// sign-in flow's raw saga_reader cookie value. The raw value never
// reaches the database (only its hash, the pending key), so a copy of
// the store cannot be brute-forced over the million codes.
func codeHash(flowToken, code string) string {
	sum := sha256.Sum256([]byte(code + "\x00" + flowToken))
	return hex.EncodeToString(sum[:])
}

func pendingKeyFor(flowToken string) string {
	sum := sha256.Sum256([]byte(flowToken))
	return hex.EncodeToString(sum[:])
}

// expiryUnix is the stored expiry (whole seconds) for a TTL: minute-
// granular production TTLs are exact; a sub-second test TTL rounds up
// to one second rather than expiring in the second it was minted.
func expiryUnix(now time.Time, ttl time.Duration) int64 {
	secs := int64((ttl + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	return now.Unix() + secs
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// AuthService owns the email sign-in state: the Resend config, the
// in-memory send limiters (per address, per IP, per UTC day —
// restart resets them, like Keystone's), and the background sends.
// A nil config disables sending; session and logout keep working so
// accounts created while email was on still resolve.
type AuthService struct {
	db  *store.Store
	cfg *EmailConfig
	// operators is the canonical-email allowlist for operator
	// publish (T9.2): canonicalAddress forms of the configured
	// SAGABREAKER_OPERATOR_EMAILS entries. Empty/nil means nobody is
	// an operator.
	operators map[string]bool

	mu          sync.Mutex
	now         func() time.Time
	byAddress   map[string][]time.Time
	byIP        map[string][]time.Time
	byVerifyIP  map[string][]time.Time
	globalDay   int64
	globalCount int

	sends sync.WaitGroup
}

func NewAuthService(db *store.Store, cfg *EmailConfig) (*AuthService, error) {
	return NewAuthServiceWithOperators(db, cfg, nil)
}

// NewAuthServiceWithOperators is NewAuthService plus the operator
// allowlist for publish (T9.2): operators holds canonical addresses
// (see ParseOperatorEmails). A nil/empty set means nobody is an
// operator, so publishing is unavailable to everyone.
func NewAuthServiceWithOperators(db *store.Store, cfg *EmailConfig, operators map[string]bool) (*AuthService, error) {
	if cfg != nil {
		if cfg.From == "" {
			cfg.From = defaultFrom
		}
		if err := checkFrom(cfg.From); err != nil {
			return nil, err
		}
		if cfg.APIBase == "" {
			cfg.APIBase = defaultAPIBase
		}
		if err := checkAPIBase(cfg.APIBase); err != nil {
			return nil, err
		}
	}
	a := &AuthService{db: db, cfg: cfg, operators: operators, byAddress: map[string][]time.Time{}, byIP: map[string][]time.Time{}, byVerifyIP: map[string][]time.Time{}}
	if cfg != nil && cfg.Now != nil {
		a.now = cfg.Now
	} else {
		a.now = time.Now
	}
	return a, nil
}

// Wait blocks until every background send launched so far has
// finished. Test seam (and shutdown accounting): production sends
// are fire-and-forget bounded by their own 15s timeout.
func (a *AuthService) Wait() { a.sends.Wait() }

func (a *AuthService) enabled() bool {
	return a.cfg != nil && a.cfg.APIKey != ""
}

// allowSend decides whether a code really goes out for this canonical
// address from this client IP, recording the send when it does. The
// caller answers generic either way; a false here stores an
// unmatchable hash over the flow's pending code.
func (a *AuthService) allowSend(canonical, ip string, now time.Time) bool {
	if !a.enabled() {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	cutoff := now.Add(-time.Hour)
	prune := func(times []time.Time) []time.Time {
		kept := times[:0]
		for _, t := range times {
			if t.After(cutoff) {
				kept = append(kept, t)
			}
		}
		return kept
	}
	perIP := a.cfg.PerIP
	if perIP <= 0 {
		perIP = ipLimitDef
	}
	ipTimes := prune(a.byIP[ip])
	a.byIP[ip] = ipTimes
	if len(ipTimes) >= perIP {
		return false
	}
	// The IP attempt counts even when the address/day caps below
	// suppress the send: starts are the resource being rationed.
	a.byIP[ip] = append(ipTimes, now)

	perAddress := a.cfg.PerAddress
	if perAddress <= 0 {
		perAddress = addrLimitDef
	}
	addrTimes := prune(a.byAddress[canonical])
	a.byAddress[canonical] = addrTimes
	if len(addrTimes) >= perAddress {
		return false
	}
	day := now.Unix() / 86400
	if a.globalDay != day {
		a.globalDay, a.globalCount = day, 0
	}
	global := a.cfg.GlobalPerDay
	if global <= 0 {
		global = globalLimitDef
	}
	if a.globalCount >= global {
		return false
	}
	a.byAddress[canonical] = append(addrTimes, now)
	a.globalCount++
	return true
}

// allowVerify is the per-IP verify limiter: at most VerifyPerIP
// attempts per client-key per hour. A refused attempt answers the
// identical generic 401 as a wrong code and never reaches the store,
// so it does not burn the pending code's own attempt budget; once
// the window slides past, the same code can still verify. Attempts
// under the cap are recorded whether the code was right or not.
func (a *AuthService) allowVerify(ip string, now time.Time) bool {
	limit := verifyLimitDef
	if a.cfg != nil && a.cfg.VerifyPerIP > 0 {
		limit = a.cfg.VerifyPerIP
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.byVerifyIP == nil {
		a.byVerifyIP = map[string][]time.Time{}
	}
	times := pruneHour(a.byVerifyIP[ip], now)
	a.byVerifyIP[ip] = times
	if len(times) >= limit {
		return false
	}
	a.byVerifyIP[ip] = append(times, now)
	return true
}

// pruneHour drops attempt timestamps at or before the hour cutoff.
func pruneHour(times []time.Time, now time.Time) []time.Time {
	cutoff := now.Add(-time.Hour)
	kept := times[:0]
	for _, t := range times {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	return kept
}

// --- client IP keying (M1) ---

// trustedAuthProxies mirrors keel gate's default trusted-proxy set:
// loopback, RFC1918, IPv4 link-local, IPv6 loopback/unique-local/
// link-local. Production topology: the container publishes no host
// port and is reachable only over the Traefik docker proxy network,
// so the direct peer is always a private/loopback proxy address and
// its forwarded headers are believable; from any other peer they are
// attacker-controlled and ignored (the peer itself is the key).
var trustedAuthProxies = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
}

// clientIPKey renders the limiter bucket key for a request, mirroring
// keel gate's clientKey semantics exactly: forwarded headers are
// consulted only from a trusted peer (CF-Connecting-IP first, then
// the rightmost X-Forwarded-For entry — the leftmost is the client's
// own claim), and IPv6 clients collapse to their /64.
func clientIPKey(r *http.Request) string {
	peer, ok := authPeerAddr(r.RemoteAddr)
	if !ok {
		return "peer:" + r.RemoteAddr
	}
	if !authTrustsPeer(peer) {
		return authAddrKey(peer)
	}
	if forwarded, ok := authParseIP(r.Header.Get("CF-Connecting-IP")); ok {
		return authAddrKey(forwarded)
	}
	if forwarded, ok := authRightmostForwardedFor(r.Header.Get("X-Forwarded-For")); ok {
		return authAddrKey(forwarded)
	}
	return authAddrKey(peer)
}

func authTrustsPeer(peer netip.Addr) bool {
	for _, prefix := range trustedAuthProxies {
		if prefix.Contains(peer) {
			return true
		}
	}
	return false
}

func authPeerAddr(remote string) (netip.Addr, bool) {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return netip.Addr{}, false
	}
	if host, _, err := net.SplitHostPort(remote); err == nil {
		return authParseIP(host)
	}
	return authParseIP(remote)
}

func authParseIP(raw string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap().WithZone(""), true
}

func authRightmostForwardedFor(header string) (netip.Addr, bool) {
	if header == "" {
		return netip.Addr{}, false
	}
	parts := strings.Split(header, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		if addr, ok := authPeerAddr(parts[i]); ok {
			return addr, true
		}
	}
	return netip.Addr{}, false
}

func authAddrKey(addr netip.Addr) string {
	if addr.Is6() {
		if prefix, err := addr.Prefix(64); err == nil {
			return prefix.String()
		}
	}
	return addr.String()
}

// --- cookie helpers ---

// requestCookieValue returns the value of a __Host- cookie with its
// legacy unprefixed name as fallback (prefixed wins when present).
// The bool reports whether either name was sent at all.
func requestCookieValue(r *http.Request, name, legacy string) (string, bool) {
	if c, err := r.Cookie(name); err == nil && c.Value != "" {
		return c.Value, true
	}
	if c, err := r.Cookie(legacy); err == nil && c.Value != "" {
		return c.Value, true
	}
	return "", false
}

func hasCookie(r *http.Request, name, legacy string) bool {
	_, ok := requestCookieValue(r, name, legacy)
	return ok
}

// hostCookie builds a __Host- cookie: Secure always (required by the
// prefix; browsers accept Secure cookies on localhost over http in
// dev), Path=/, HttpOnly. Browsers on a real https origin need no
// special handling.
func hostCookie(name, value string, sameSite http.SameSite, maxAge int) *http.Cookie {
	return &http.Cookie{Name: name, Value: value, HttpOnly: true, SameSite: sameSite,
		Path: "/", Secure: true, MaxAge: maxAge}
}

// ensureAnonCookie returns the flow's raw saga_reader token, minting
// and setting the cookie exactly like the works owner path when it is
// absent or malformed. A legacy-named cookie is accepted for
// continuity and rotated: the same value is re-set under the __Host-
// name and the legacy name is cleared. The returned owner is its
// reader- digest.
func ensureAnonCookie(w http.ResponseWriter, r *http.Request) (string, string, error) {
	value, present := requestCookieValue(r, ownerCookie, legacyOwnerCookie)
	if !present || !id.Valid(value) {
		token, err := id.New()
		if err != nil {
			return "", "", err
		}
		http.SetCookie(w, hostCookie(ownerCookie, token, http.SameSiteStrictMode, 365*24*60*60))
		value = token
	} else if _, err := r.Cookie(ownerCookie); err != nil {
		// Legacy name only: rotate onto the prefixed name, clear legacy.
		http.SetCookie(w, hostCookie(ownerCookie, value, http.SameSiteStrictMode, 365*24*60*60))
		http.SetCookie(w, &http.Cookie{Name: legacyOwnerCookie, Value: "", HttpOnly: true,
			SameSite: http.SameSiteStrictMode, Path: "/", Secure: true, MaxAge: -1})
	}
	sum := sha256.Sum256([]byte(value))
	return value, fmt.Sprintf("reader-%x", sum), nil
}

// anonOwnerOf derives the anonymous owner from the request's
// saga_reader cookie (prefixed or legacy) without minting one (""
// when absent/malformed).
func anonOwnerOf(r *http.Request) string {
	value, present := requestCookieValue(r, ownerCookie, legacyOwnerCookie)
	if !present || !id.Valid(value) {
		return ""
	}
	sum := sha256.Sum256([]byte(value))
	return fmt.Sprintf("reader-%x", sum)
}

// accountFromRequest resolves the saga_account cookie (prefixed or
// legacy) to an account without minting anything. A missing, unknown
// or expired session is simply not signed in. Expiry is judged by
// the service clock (a.now), the single clock source for auth.
func (a *AuthService) accountFromRequest(r *http.Request) (accountID, email string, ok bool) {
	if a == nil || a.db == nil {
		return "", "", false
	}
	value, present := requestCookieValue(r, accountCookie, legacyAccountCookie)
	if !present {
		return "", "", false
	}
	id2, em, found, err := a.db.AccountBySessionToken(r.Context(), tokenHash(value), a.now().Unix())
	if err != nil || !found {
		return "", "", false
	}
	return id2, em, true
}

// accountOwner resolves the effective owner for a request: a valid
// account session wins; otherwise the anonymous saga_reader identity
// (minting its cookie when needed), exactly as before accounts
// existed. Every owner-scoped handler goes through here so signed-in
// identity flows into works, sessions, analyses, questions and
// erasure guards consistently. Session expiry uses the AuthService
// clock (auth.now), never a second time source.
func accountOwner(auth *AuthService, w http.ResponseWriter, r *http.Request) (string, error) {
	if auth != nil {
		if accountID, _, ok := auth.accountFromRequest(r); ok {
			return accountID, nil
		}
	}
	_, who, err := ensureAnonCookie(w, r)
	return who, err
}

func (a *AuthService) setAccountCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, hostCookie(accountCookie, token, http.SameSiteLaxMode,
		int(a.cfg.sessionTTL().Seconds())))
}

// clearAccountCookie expires BOTH cookie names (prefixed and legacy),
// so a rotated-out legacy cookie cannot resurrect a session.
func (a *AuthService) clearAccountCookie(w http.ResponseWriter, r *http.Request) {
	for _, name := range []string{accountCookie, legacyAccountCookie} {
		http.SetCookie(w, &http.Cookie{
			Name: name, Value: "", HttpOnly: true, SameSite: http.SameSiteLaxMode,
			Path: "/", Secure: true, MaxAge: -1,
		})
	}
}

// --- handlers ---

type emailStartInput struct {
	Email string `json:"email"`
}

type emailVerifyInput struct {
	Email string `json:"email"`
	Code  string `json:"code"`
}

// emailMessage builds subject, plain text and a minimal HTML part:
// the code, its expiry and "ignore it if you did not ask"; no links,
// images or tracking (Keystone's shape, Sagabreaker wording).
func emailMessage(code string, minutes int) (string, string, string) {
	subject := fmt.Sprintf("Your Sagabreaker sign-in code: %s", code)
	text := fmt.Sprintf(
		"Your Sagabreaker sign-in code is %s\n\n"+
			"Type it into the sign-in page. It expires in %d minutes and works once.\n\n"+
			"If you did not ask for this code, ignore this email: nobody can sign in without it.\n",
		code, minutes)
	escaped := html.EscapeString(code)
	h := "<!doctype html><html><body style=\"font-family:system-ui,sans-serif\">" +
		"<p>Your Sagabreaker sign-in code is</p>" +
		fmt.Sprintf("<p style=\"font-size:28px;font-weight:bold;letter-spacing:4px\">%s</p>", escaped) +
		fmt.Sprintf("<p>Type it into the sign-in page. It expires in %d minutes and works once.</p>", minutes) +
		"<p>If you did not ask for this code, ignore this email: nobody can sign in without it.</p>" +
		"</body></html>"
	return subject, text, h
}

// sendCode mails one code through Resend in the caller's goroutine
// (the background launcher) and returns Resend's status. The error
// carries only the status: never the key, the address or Resend's
// body.
func (a *AuthService) sendCode(to, code string) (int, error) {
	subject, text, h := emailMessage(code, int(a.cfg.codeTTL()/time.Minute))
	payload := map[string]any{
		"from": a.cfg.From, "to": []string{to}, "subject": subject, "text": text, "html": h,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(a.cfg.APIBase, "/")+"/emails", bytes.NewReader(raw))
	if err != nil {
		return 0, fmt.Errorf("resend request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.APIKey)
	req.Header.Set("Content-Type", "application/json")
	client := a.cfg.HTTPClient
	if client == nil {
		client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("resend request failed")
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return res.StatusCode, fmt.Errorf("resend status %d", res.StatusCode)
	}
	return res.StatusCode, nil
}

func (a *AuthService) start(w http.ResponseWriter, r *http.Request) {
	raw, err := readBody(w, r, 32<<10)
	if err != nil {
		fail(w, err)
		return
	}
	var in emailStartInput
	if decode(raw, &in) != nil {
		fail(w, invalid)
		return
	}
	normalized, err := normalizeAddress(in.Email)
	if err != nil {
		fail(w, invalid)
		return
	}
	flowToken, _, err := ensureAnonCookie(w, r)
	if err != nil {
		fail(w, err)
		return
	}
	now := a.now()
	// Opportunistic retention sweep: expired pending codes from
	// flows that never verified are deleted here (best-effort; a
	// failed sweep never changes the generic response).
	_ = a.db.SweepExpiredEmailCodes(r.Context(), now.Unix())
	canonical := canonicalAddress(normalized)
	accountID := accountIDFor(normalized)
	sends := a.allowSend(canonical, clientIPKey(r), now)
	code := ""
	stored := ""
	if sends {
		code = newEmailCode()
		stored = codeHash(flowToken, code)
	} else {
		stored = tokenHash("unmatchable\x00" + randHex(16))
	}
	if err := a.db.PutEmailCode(r.Context(), pendingKeyFor(flowToken), accountID,
		stored, expiryUnix(now, a.cfg.codeTTL()), now.Unix()); err != nil {
		fail(w, err)
		return
	}
	if sends {
		a.sends.Add(1)
		go func(to, c string) {
			defer a.sends.Done()
			status, err := a.sendCode(to, c)
			if err != nil {
				// Status only: never the key, the address or the body.
				slog.Warn("email sign-in code not sent", "error", err.Error())
			} else {
				slog.Info("email sign-in code sent", "status", status)
			}
		}(normalized, code)
	}
	respond(w, http.StatusOK, map[string]bool{"ok": true})
}

var wrongCode = func(w http.ResponseWriter) {
	_ = wire.WriteError(w, http.StatusUnauthorized, "invalid_code",
		"That code is not right, has expired or has been used up. Check the email, or ask for a new code.", nil)
}

func (a *AuthService) verify(w http.ResponseWriter, r *http.Request) {
	raw, err := readBody(w, r, 32<<10)
	if err != nil {
		fail(w, err)
		return
	}
	var in emailVerifyInput
	if decode(raw, &in) != nil {
		fail(w, invalid)
		return
	}
	normalized, err := normalizeAddress(in.Email)
	if err != nil {
		fail(w, invalid)
		return
	}
	// Per-IP verify throttle before anything else: over the cap the
	// answer is the identical generic 401 and the pending code's own
	// attempt budget is not touched.
	if !a.allowVerify(clientIPKey(r), a.now()) {
		wrongCode(w)
		return
	}
	// The pending code belongs to this browser flow: mint the
	// anonymous cookie first when absent (a verify with no start
	// simply finds no pending code for the fresh flow).
	flowToken, anonOwner, err := ensureAnonCookie(w, r)
	if err != nil {
		fail(w, err)
		return
	}
	// Whitespace is ignored (pasted codes); anything else that is
	// not the code is simply a wrong guess costing one attempt.
	var sb strings.Builder
	for _, c := range in.Code {
		if !unicode.IsSpace(c) {
			sb.WriteRune(c)
		}
	}
	presented := codeHash(flowToken, sb.String())
	now := a.now()
	ok, err := a.db.CheckEmailCode(r.Context(), pendingKeyFor(flowToken),
		accountIDFor(normalized), presented, now.Unix(), maxCodeAttempts)
	if err != nil {
		fail(w, err)
		return
	}
	if !ok {
		wrongCode(w)
		return
	}
	accountID := accountIDFor(normalized)
	// No address is stored with the pending code (migration 0016):
	// the display form comes from this verify request's normalised
	// address; UpsertAccount keeps the first-seen form on conflicts.
	storedEmail, err := a.db.UpsertAccount(r.Context(), accountID, normalized, now.Unix())
	if err != nil {
		fail(w, err)
		return
	}
	// Migrate this browser's anonymous footprint to the account in
	// one transaction (a fresh minted cookie owns nothing, so the
	// migration is a no-op then).
	if anonOwner != "" && anonOwner != accountID {
		if err := a.db.MigrateAnonOwner(r.Context(), anonOwner, accountID); err != nil {
			fail(w, err)
			return
		}
	}
	// Opportunistic session sweep on sign-in (best-effort).
	_ = a.db.SweepExpiredSessions(r.Context(), now.Unix())
	token := randHex(32)
	if err := a.db.CreateAccountSession(r.Context(), tokenHash(token), accountID,
		now.Unix(), expiryUnix(now, a.cfg.sessionTTL())); err != nil {
		fail(w, err)
		return
	}
	a.setAccountCookie(w, r, token)
	respond(w, http.StatusOK, map[string]string{"email": storedEmail})
}

func (a *AuthService) logout(w http.ResponseWriter, r *http.Request) {
	if value, present := requestCookieValue(r, accountCookie, legacyAccountCookie); present {
		_ = a.db.DeleteAccountSession(r.Context(), tokenHash(value))
	}
	a.clearAccountCookie(w, r)
	respond(w, http.StatusOK, map[string]bool{"ok": true})
}

type sessionResponse struct {
	EmailEnabled bool `json:"email_enabled"`
	// Operator mirrors account.operator at the top level so clients
	// can read the publish affordance without unwrapping the account
	// (T9.2). True only for a resolved account session whose email is
	// on the operator allowlist.
	Operator bool            `json:"operator"`
	Account  *sessionAccount `json:"account"`
}

type sessionAccount struct {
	Email string `json:"email"`
	// Operator reports whether this account's email is on the
	// server-side SAGABREAKER_OPERATOR_EMAILS allowlist (T9.2); it
	// only gates the client's Publish affordance — the publish
	// endpoint re-checks server-side on every call.
	Operator bool `json:"operator"`
}

func (a *AuthService) session(w http.ResponseWriter, r *http.Request) {
	out := sessionResponse{EmailEnabled: a.enabled()}
	if hasCookie(r, accountCookie, legacyAccountCookie) {
		if _, email, ok := a.accountFromRequest(r); ok {
			operator := a.IsOperatorEmail(email)
			out.Operator = operator
			out.Account = &sessionAccount{Email: email, Operator: operator}
		} else {
			// Expired or revoked: report signed-out and clear both names.
			a.clearAccountCookie(w, r)
		}
	}
	respond(w, http.StatusOK, out)
}

// --- gate bypass ---

// peekOwner resolves the caller's effective owner WITHOUT minting
// an anonymous cookie: a valid account session wins (its account
// id), else the saga_reader cookie digest when present, else "".
// It mirrors accountOwner's precedence so gate decisions agree with
// the owner every handler will derive.
func peekOwner(auth *AuthService, r *http.Request) string {
	if auth != nil {
		if accountID, _, ok := auth.accountFromRequest(r); ok {
			return accountID
		}
	}
	return anonOwnerOf(r)
}

// workGateAuthorized reports whether the caller may reach a paid
// handler by rate limit alone under the final T9.4 authorization
// policy: the target work is public, or the caller is the work's
// owner (anonymous saga_reader cookie or migrated account owner).
// Everyone else — including a signed-in non-owner on a private
// work — falls through to the passcode gate. Identity is peeked
// read-only; an absent/foreign work is simply not authorized here
// and the gated handler answers as before.
func workGateAuthorized(auth *AuthService, db *store.Store, r *http.Request) bool {
	if db == nil {
		return false
	}
	workID := r.PathValue("work")
	if workID == "" {
		return false
	}
	vis, err := db.WorkVisibility(r.Context(), workID)
	if err != nil {
		return false
	}
	if vis.Public {
		return true
	}
	who := peekOwner(auth, r)
	return who != "" && who == vis.Owner
}

// limiterOnlyHandler wraps next with a passcode-free gate carrying
// only the rule's rate limiter (a gate with no passcode configured
// admits everyone to the limiter). Used for the authorized and
// zero-inference branches, which are limited exactly once.
//
// TrustedProxies is explicitly empty to match the main gate's
// construction in RegisterReaderWithAuthAndOperators: with a nil
// list keel defaults to trusting loopback/RFC1918 peers and
// believing their X-Forwarded-For, which would let a caller behind
// a trusted peer rotate XFF to mint fresh per-client buckets and
// evade the burst limit on these branches while the gated branch
// correctly keyed on the peer address (T9.4 fix round 2). Bucket
// separation is by rule name within each gate instance, and every
// request passes exactly one branch, so per-branch gate instances
// preserve exactly-once limiting per request.
func limiterOnlyHandler(rule gate.Rule, next http.Handler) (http.Handler, error) {
	limiterOnly, err := gate.New(gate.Config{TrustedProxies: []netip.Prefix{}})
	if err != nil {
		return nil, err
	}
	return limiterOnly.Protect(rule, next)
}

// protectPaid wraps a paid handler under the final authorization
// policy (T9.4): requests authorized by work visibility (public
// work, or the caller is the work's owner) pass through a
// limiter-only gate; all others pass the shared passcode gate,
// which accepts the configured X-Passcode header/cookie as the
// operator break-glass and otherwise refuses with the unchanged
// 403 passcode_required envelope. Both branches are rate-limited
// exactly once. A signed-in account no longer injects the operator
// passcode: the cases it used to cover are exactly the public and
// owner branches above (a signed-in non-owner on a private work
// could never resolve that work's session scope anyway).
func protectPaid(auth *AuthService, db *store.Store, passcode string, g *gate.Gate, rule gate.Rule, next http.Handler) (http.Handler, error) {
	if g == nil {
		return next, nil
	}
	gated, err := g.Protect(rule, next)
	if err != nil {
		return nil, err
	}
	limited, err := limiterOnlyHandler(rule, next)
	if err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if workGateAuthorized(auth, db, r) {
			limited.ServeHTTP(w, r)
			return
		}
		gated.ServeHTTP(w, r)
	}), nil
}

// protectReplayOrPaid serves a zero-inference committed replay
// (recap Get / committed detail job) through the limiter-only gate
// when replayable reports the exact request already committed, and
// otherwise delegates to the work-aware paid handler. The replayable
// probe must be side-effect-free on the response (it may register a
// committed detail job in memory); replayServe re-checks and writes.
func protectReplayOrPaid(auth *AuthService, db *store.Store, passcode string, g *gate.Gate, rule gate.Rule, next http.Handler, replayable func(*http.Request) bool, replayServe http.Handler) (http.Handler, error) {
	if g == nil {
		return next, nil
	}
	paid, err := protectPaid(auth, db, passcode, g, rule, next)
	if err != nil {
		return nil, err
	}
	limited, err := limiterOnlyHandler(rule, replayServe)
	if err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if replayable(r) {
			limited.ServeHTTP(w, r)
			return
		}
		paid.ServeHTTP(w, r)
	}), nil
}
