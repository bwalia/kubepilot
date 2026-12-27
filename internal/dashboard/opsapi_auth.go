package dashboard

// "Login with OpsAPI" for the dashboard.
//
// OpsAPI is the identity provider. A browser without a session is sent to
//
//	<OpsAPI>/auth/signin?frontend_url=<PublicURL>&from=<state>
//
// which signs the person in (email + password, emailed code, Google, or the
// existing OpsAPI session) and comes back to
//
//	<PublicURL>/auth/callback?token=<OpsAPI JWT>&redirect=<state>
//
// The callback checks the state against the cookie it set, asks OpsAPI who the
// token belongs to (GET /auth/me, so KubePilot never needs OpsAPI's signing
// key), lets in only an active account whose email is on the allowlist, and
// then issues its own HMAC-signed session cookie. The OpsAPI token is not kept.
//
// Who may sign in is an allowlist with three kinds of entry; matching any one
// is enough:
//   - AllowedEmails:     specific people.
//   - AllowedNamespaces: a group — active members of an active OpsAPI
//                        namespace (team), managed in the OpsAPI admin UI.
//   - AllowedRoles:      OpsAPI's global roles, e.g. "administrative".
//
// At least one entry is required: OpsAPI accounts can be self-registered, and
// this dashboard can see (and, when enabled, change) whole clusters. The
// session records which entry let the person in; removing that entry from the
// config ends the session. Removing someone from a namespace or role in OpsAPI
// takes effect at their next sign-in (at most SessionTTL later).

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	sessionCookieName = "kp_session"
	stateCookieName   = "kp_oauth_state"
	defaultSessionTTL = 12 * time.Hour
	stateTTL          = 10 * time.Minute
)

// OpsAPIAuthConfig turns on "Login with OpsAPI". Zero value = off.
type OpsAPIAuthConfig struct {
	// URL is OpsAPI's base URL, e.g. https://opsapi.workstation.co.uk.
	URL string
	// PublicURL is this dashboard's origin as the browser sees it, e.g.
	// https://k3s1.diytaxreturn.co.uk. OpsAPI must trust it (its
	// PASSWORD_RESET_ALLOWED_ORIGINS or CORS allow-list), and only hands the
	// token back to it.
	PublicURL string
	// AllowedEmails may sign in (case-insensitive).
	AllowedEmails []string
	// AllowedNamespaces: active members of these OpsAPI namespaces (slugs,
	// case-insensitive) may sign in.
	AllowedNamespaces []string
	// AllowedRoles: holders of these OpsAPI global roles may sign in.
	AllowedRoles []string
	// SessionSecret signs session cookies. Empty = a random key per process,
	// so every restart signs everyone out.
	SessionSecret string
	// SessionTTL defaults to 12h.
	SessionTTL time.Duration
	// HTTPClient is used to call OpsAPI; nil = a client with a 10s timeout.
	HTTPClient *http.Client
}

// Enabled reports whether OpsAPI login is configured.
func (c OpsAPIAuthConfig) Enabled() bool { return strings.TrimSpace(c.URL) != "" }

// Validate checks a config that is Enabled.
func (c OpsAPIAuthConfig) Validate() error {
	for name, raw := range map[string]string{"OpsAPI URL": c.URL, "public URL": c.PublicURL} {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("opsapi login: %s %q must be an absolute http(s) URL", name, raw)
		}
	}
	if len(normalizeSet(c.AllowedEmails))+len(normalizeSet(c.AllowedNamespaces))+len(normalizeSet(c.AllowedRoles)) == 0 {
		return errors.New("opsapi login: set allowed emails, namespaces or roles; any OpsAPI account could sign in otherwise")
	}
	return nil
}

func normalizeSet(in []string) map[string]bool {
	out := map[string]bool{}
	for _, e := range in {
		e = strings.ToLower(strings.TrimSpace(e))
		if e != "" {
			out[e] = true
		}
	}
	return out
}

type opsapiAuth struct {
	base      string // OpsAPI, no trailing slash
	public    string // our origin, no trailing slash
	secure    bool   // set Secure on cookies
	emails    map[string]bool
	groups    map[string]bool // OpsAPI namespace slugs
	roles     map[string]bool // OpsAPI global role names
	key       []byte
	ttl       time.Duration
	client    *http.Client
	now       func() time.Time
	loginPage *template.Template
}

func newOpsAPIAuth(cfg OpsAPIAuthConfig) (*opsapiAuth, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	key := []byte(strings.TrimSpace(cfg.SessionSecret))
	if len(key) == 0 {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
	}
	ttl := cfg.SessionTTL
	if ttl <= 0 {
		ttl = defaultSessionTTL
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	public := strings.TrimRight(strings.TrimSpace(cfg.PublicURL), "/")
	return &opsapiAuth{
		base:      strings.TrimRight(strings.TrimSpace(cfg.URL), "/"),
		public:    public,
		secure:    strings.HasPrefix(public, "https://"),
		emails:    normalizeSet(cfg.AllowedEmails),
		groups:    normalizeSet(cfg.AllowedNamespaces),
		roles:     normalizeSet(cfg.AllowedRoles),
		key:       key,
		ttl:       ttl,
		client:    client,
		now:       time.Now,
		loginPage: template.Must(template.New("login").Parse(loginPageHTML)),
	}, nil
}

// ── Session cookie: base64(email|expiry|grant) "." hex(HMAC-SHA256) ─────────
//
// grant is the allowlist entry that let the person in: "email",
// "namespace:<slug>" or "role:<name>".

func (a *opsapiAuth) sign(payload string) string {
	m := hmac.New(sha256.New, a.key)
	m.Write([]byte(payload))
	return hex.EncodeToString(m.Sum(nil))
}

func (a *opsapiAuth) newSession(email, grant string) string {
	payload := email + "|" + strconv.FormatInt(a.now().Add(a.ttl).Unix(), 10) + "|" + grant
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + a.sign(payload)
}

// sessionEmail returns the signed-in email, or "" for no valid session.
func (a *opsapiAuth) sessionEmail(r *http.Request) string {
	c, err := r.Cookie(sessionCookieName)
	if err != nil {
		return ""
	}
	enc, mac, ok := strings.Cut(c.Value, ".")
	if !ok {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil {
		return ""
	}
	payload := string(raw)
	if !hmac.Equal([]byte(mac), []byte(a.sign(payload))) {
		return ""
	}
	parts := strings.SplitN(payload, "|", 3)
	if len(parts) != 3 {
		return ""
	}
	email, exp, grant := parts[0], parts[1], parts[2]
	expUnix, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || a.now().Unix() >= expUnix {
		return ""
	}
	// Removing the entry that let someone in ends their session (the config
	// is read at startup, so: at the next restart).
	if !a.grantStillAllowed(email, grant) {
		return ""
	}
	return email
}

func (a *opsapiAuth) grantStillAllowed(email, grant string) bool {
	kind, value, _ := strings.Cut(grant, ":")
	switch kind {
	case "email":
		return a.emails[email]
	case "namespace":
		return a.groups[value]
	case "role":
		return a.roles[value]
	}
	return false
}

// grantFor returns the allowlist entry that admits this OpsAPI identity, or "".
// Specific people first, so their session survives a group being removed.
func (a *opsapiAuth) grantFor(id opsapiIdentity) string {
	if a.emails[id.Email] {
		return "email"
	}
	for _, ns := range id.Namespaces {
		if a.groups[ns] {
			return "namespace:" + ns
		}
	}
	for _, r := range id.Roles {
		if a.roles[r] {
			return "role:" + r
		}
	}
	return ""
}

func (a *opsapiAuth) setCookie(w http.ResponseWriter, name, value string, maxAge time.Duration) {
	c := &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   a.secure,
		// Lax: sent on the top-level GET back from OpsAPI, never on a
		// cross-site POST, so it doubles as the CSRF defence for the API.
		SameSite: http.SameSiteLaxMode,
	}
	if maxAge < 0 {
		c.MaxAge = -1
	} else {
		c.MaxAge = int(maxAge.Seconds())
	}
	http.SetCookie(w, c)
}

// ── Routes ──────────────────────────────────────────────────────────────────

// isAuthRoute matches the routes that must work without a session.
func isAuthRoute(path string) bool {
	switch path {
	case "/auth/login", "/auth/start", "/auth/callback", "/auth/logout", "/auth/session":
		return true
	}
	return false
}

func (a *opsapiAuth) serveHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	switch r.URL.Path {
	case "/auth/login":
		a.handleLoginPage(w, r, "")
	case "/auth/start":
		a.handleStart(w, r)
	case "/auth/callback":
		a.handleCallback(w, r)
	case "/auth/logout":
		a.setCookie(w, sessionCookieName, "", -1)
		http.Redirect(w, r, a.base+"/auth/signout?frontend_url="+url.QueryEscape(a.public), http.StatusFound)
	case "/auth/session":
		w.Header().Set("Content-Type", "application/json")
		email := a.sessionEmail(r)
		if email == "" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"authenticated":false}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"authenticated": true, "email": email})
	default:
		http.NotFound(w, r)
	}
}

// safeNext keeps a post-login redirect on this site: a local absolute path.
func safeNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") ||
		strings.HasPrefix(next, "/\\") || strings.HasPrefix(next, "/auth/") {
		return "/"
	}
	if u, err := url.Parse(next); err != nil || u.Scheme != "" || u.Host != "" {
		return "/"
	}
	return next
}

func (a *opsapiAuth) handleLoginPage(w http.ResponseWriter, r *http.Request, errMsg string) {
	next := safeNext(r.URL.Query().Get("next"))
	if errMsg == "" && a.sessionEmail(r) != "" {
		http.Redirect(w, r, next, http.StatusFound)
		return
	}
	host, origin := a.base, a.base
	if u, err := url.Parse(a.base); err == nil {
		host, origin = u.Host, u.Scheme+"://"+u.Host
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// The form posts to /auth/start, which redirects to OpsAPI. Browsers check
	// form-action against every hop of that redirect, so OpsAPI must be listed.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self' "+origin+"; frame-ancestors 'none'")
	w.Header().Set("X-Frame-Options", "DENY")
	status := http.StatusOK
	if errMsg != "" {
		status = http.StatusForbidden
	}
	w.WriteHeader(status)
	_ = a.loginPage.Execute(w, map[string]string{"Next": next, "Error": errMsg, "OpsAPIHost": host})
}

// handleStart sends the browser to OpsAPI with a fresh state bound to a cookie.
func (a *opsapiAuth) handleStart(w http.ResponseWriter, r *http.Request) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		http.Error(w, "could not start sign-in", http.StatusInternalServerError)
		return
	}
	state := hex.EncodeToString(buf)
	next := safeNext(r.URL.Query().Get("next"))
	// The cookie carries the state and where to go afterwards; OpsAPI only
	// sees the state (its `from` allows [A-Za-z0-9-._~/] only).
	value := state + "|" + base64.RawURLEncoding.EncodeToString([]byte(next))
	a.setCookie(w, stateCookieName, value+"."+a.sign("state|"+value), stateTTL)
	q := url.Values{}
	q.Set("frontend_url", a.public)
	q.Set("from", state)
	if r.URL.Query().Get("prompt") == "login" {
		q.Set("prompt", "login")
	}
	http.Redirect(w, r, a.base+"/auth/signin?"+q.Encode(), http.StatusFound)
}

func (a *opsapiAuth) readState(r *http.Request) (state, next string, ok bool) {
	c, err := r.Cookie(stateCookieName)
	if err != nil {
		return "", "", false
	}
	value, mac, found := strings.Cut(c.Value, ".")
	if !found || !hmac.Equal([]byte(mac), []byte(a.sign("state|"+value))) {
		return "", "", false
	}
	state, encNext, found := strings.Cut(value, "|")
	if !found {
		return "", "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(encNext)
	if err != nil {
		return "", "", false
	}
	return state, safeNext(string(raw)), true
}

type opsapiMe struct {
	User struct {
		Email  string `json:"email"`
		Active *bool  `json:"active"`
		Roles  []struct {
			RoleName string `json:"role_name"`
			Name     string `json:"name"`
		} `json:"roles"`
	} `json:"user"`
	// OpsAPI lists only namespaces the user is an active member of, and only
	// active ones; status is checked again here in case that ever changes.
	Namespaces []struct {
		Slug         string `json:"slug"`
		Status       string `json:"status"`
		MemberStatus string `json:"member_status"`
	} `json:"namespaces"`
}

// opsapiIdentity is what /auth/me says about a token, normalized.
type opsapiIdentity struct {
	Email      string
	Namespaces []string
	Roles      []string
}

func activeOrEmpty(s string) bool { return s == "" || strings.EqualFold(s, "active") }

var errNotAuthenticated = errors.New("opsapi did not accept the token")

// whoAmI asks OpsAPI whose token this is.
// redeemLoginCode swaps the one-time login_code OpsAPI sends instead of a
// long token for the token itself (POST /auth/saml/exchange, single use).
func (a *opsapiAuth) redeemLoginCode(ctx context.Context, code string) (string, error) {
	payload, _ := json.Marshal(map[string]string{"code": code})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base+"/auth/saml/exchange", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("calling OpsAPI: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return "", errNotAuthenticated
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("OpsAPI /auth/saml/exchange returned HTTP %d", resp.StatusCode)
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &out); err != nil || strings.TrimSpace(out.Token) == "" {
		return "", errNotAuthenticated
	}
	return strings.TrimSpace(out.Token), nil
}

func (a *opsapiAuth) whoAmI(ctx context.Context, token string) (opsapiIdentity, error) {
	var id opsapiIdentity
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+"/auth/me", nil)
	if err != nil {
		return id, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return id, fmt.Errorf("calling OpsAPI: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return id, errNotAuthenticated
	}
	if resp.StatusCode != http.StatusOK {
		return id, fmt.Errorf("OpsAPI /auth/me returned HTTP %d", resp.StatusCode)
	}
	var me opsapiMe
	if err := json.Unmarshal(body, &me); err != nil {
		return id, fmt.Errorf("reading OpsAPI /auth/me: %w", err)
	}
	if me.User.Active != nil && !*me.User.Active {
		return id, errNotAuthenticated
	}
	id.Email = strings.ToLower(strings.TrimSpace(me.User.Email))
	if id.Email == "" {
		return id, errors.New("OpsAPI /auth/me returned no email")
	}
	for _, ns := range me.Namespaces {
		slug := strings.ToLower(strings.TrimSpace(ns.Slug))
		if slug != "" && activeOrEmpty(ns.Status) && activeOrEmpty(ns.MemberStatus) {
			id.Namespaces = append(id.Namespaces, slug)
		}
	}
	for _, r := range me.User.Roles {
		name := r.RoleName
		if name == "" {
			name = r.Name
		}
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
			id.Roles = append(id.Roles, name)
		}
	}
	return id, nil
}

func (a *opsapiAuth) handleCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	token := strings.TrimSpace(q.Get("token"))
	code := strings.TrimSpace(q.Get("login_code"))
	state, next, ok := a.readState(r)
	// The state cookie is single-use.
	a.setCookie(w, stateCookieName, "", -1)
	if !ok || (token == "" && code == "") || !hmac.Equal([]byte(state), []byte(q.Get("redirect"))) {
		a.handleLoginPage(w, withNext(r, next), "That sign-in link has expired or was not started here. Please sign in again.")
		return
	}
	if token == "" {
		// A long token (an account in many workspaces) comes back as a
		// one-time code instead, so the redirect fits proxy header limits.
		t, err := a.redeemLoginCode(r.Context(), code)
		if err != nil {
			msg := "OpsAPI could not be reached to confirm your sign-in. Please try again."
			if errors.Is(err, errNotAuthenticated) {
				msg = "That sign-in link has expired. Please sign in again."
			}
			a.handleLoginPage(w, withNext(r, next), msg)
			return
		}
		token = t
	}
	id, err := a.whoAmI(r.Context(), token)
	if err != nil {
		msg := "OpsAPI could not be reached to confirm your sign-in. Please try again."
		if errors.Is(err, errNotAuthenticated) {
			msg = "OpsAPI did not accept that sign-in. Please sign in again."
		}
		a.handleLoginPage(w, withNext(r, next), msg)
		return
	}
	grant := a.grantFor(id)
	if grant == "" {
		a.handleLoginPage(w, withNext(r, next), id.Email+" is signed in to OpsAPI but is not allowed to use this KubePilot dashboard.")
		return
	}
	a.setCookie(w, sessionCookieName, a.newSession(id.Email, grant), a.ttl)
	http.Redirect(w, r, next, http.StatusFound)
}

// withNext rewrites the request's query to carry only next, for re-rendering
// the login page (and so the OpsAPI token never ends up in a link).
func withNext(r *http.Request, next string) *http.Request {
	r2 := r.Clone(r.Context())
	u := *r.URL
	u.RawQuery = url.Values{"next": {next}}.Encode()
	r2.URL = &u
	return r2
}

// wantsHTML is a browser page load (not an XHR/API call).
func wantsHTML(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		return false
	}
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

const loginPageHTML = `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Sign in · KubePilot</title>
<style>
:root{color-scheme:light dark;--fg:#16181d;--muted:#5d6472;--bg:#f4f5f7;--card:#fff;--line:#dfe2e8;--accent:#3b5bdb;--err:#c92a2a}
@media (prefers-color-scheme:dark){:root{--fg:#e8eaee;--muted:#9aa1ad;--bg:#111317;--card:#1a1d23;--line:#2c3038;--accent:#5c7cfa;--err:#ff8787}}
*{box-sizing:border-box}body{margin:0;min-height:100vh;display:grid;place-items:center;background:var(--bg);color:var(--fg);
font:15px/1.5 system-ui,-apple-system,"Segoe UI",sans-serif}
main{width:min(380px,92vw);background:var(--card);border:1px solid var(--line);border-radius:14px;padding:32px 28px}
h1{font-size:20px;margin:0 0 4px}p{margin:0 0 20px;color:var(--muted)}
.err{color:var(--err);margin:0 0 16px}
button{width:100%;padding:11px 14px;border:0;border-radius:9px;background:var(--accent);color:#fff;font:600 15px system-ui,sans-serif;cursor:pointer}
small{display:block;margin-top:14px;color:var(--muted);text-align:center}
</style></head>
<body><main>
<h1>KubePilot</h1>
<p>Sign in with your OpsAPI account to open the dashboard.</p>
{{if .Error}}<p class="err" role="alert">{{.Error}}</p>{{end}}
<form method="get" action="/auth/start">
<input type="hidden" name="next" value="{{.Next}}">
{{if .Error}}<input type="hidden" name="prompt" value="login">{{end}}
<button type="submit">Sign in with OpsAPI</button>
</form>
<small>You will be sent to {{.OpsAPIHost}}</small>
</main></body></html>
`
