package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// fakeOpsAPI answers /auth/me: "good" is an allowed user, "other" a valid
// account not on the allowlist, "inactive" a deactivated one; anything else 401.
func fakeOpsAPI(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/saml/exchange" && r.Method == http.MethodPost {
			w.Header().Set("Content-Type", "application/json")
			var b struct{ Code string }
			_ = json.NewDecoder(r.Body).Decode(&b)
			if b.Code != "code-good" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"This sign-in link has expired."}`))
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"token":"good"}`))
			return
		}
		if r.URL.Path != "/auth/me" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Header.Get("Authorization") {
		case "Bearer good":
			_, _ = w.Write([]byte(`{"user":{"email":"Ops@Example.com","active":true}}`))
		case "Bearer other":
			_, _ = w.Write([]byte(`{"user":{"email":"someone@example.com","active":true}}`))
		case "Bearer team":
			_, _ = w.Write([]byte(`{"user":{"email":"dev@example.com","active":true,"roles":[{"role_name":"member"}]},
				"namespaces":[{"slug":"other-team","status":"active","member_status":"active"},
				              {"slug":"Platform-Team","status":"active","member_status":"active"}]}`))
		case "Bearer suspended-member":
			_, _ = w.Write([]byte(`{"user":{"email":"dev@example.com","active":true},
				"namespaces":[{"slug":"platform-team","status":"active","member_status":"suspended"}]}`))
		case "Bearer admin-role":
			_, _ = w.Write([]byte(`{"user":{"email":"boss@example.com","active":true,"roles":[{"name":"Administrative"}]}}`))
		case "Bearer inactive":
			_, _ = w.Write([]byte(`{"user":{"email":"ops@example.com","active":false}}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"Not authenticated"}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func testAuthHandler(t *testing.T, opsURL string) http.Handler {
	t.Helper()
	app := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("app")) })
	cfg := AuthConfig{
		Enabled:  true,
		Username: "admin",
		Password: "pw",
		OpsAPI: OpsAPIAuthConfig{
			URL:               opsURL,
			PublicURL:         "https://kp.example.com",
			AllowedEmails:     []string{"ops@example.com"},
			AllowedNamespaces: []string{"platform-team"},
			AllowedRoles:      []string{"administrative"},
			SessionSecret:     "test-secret",
		},
	}
	if err := ValidateAuthConfig(cfg); err != nil {
		t.Fatal(err)
	}
	h, err := newAuthHandler(app, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func do(h http.Handler, method, target string, mutate func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	if mutate != nil {
		mutate(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func cookie(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// signIn runs /auth/start then /auth/callback with the given OpsAPI token.
func signIn(t *testing.T, h http.Handler, token, next string) *httptest.ResponseRecorder {
	return signInWith(t, h, "token="+token, next)
}

func signInWith(t *testing.T, h http.Handler, param, next string) *httptest.ResponseRecorder {
	t.Helper()
	start := do(h, http.MethodGet, "/auth/start?next="+url.QueryEscape(next), nil)
	if start.Code != http.StatusFound {
		t.Fatalf("start: got %d", start.Code)
	}
	loc, _ := url.Parse(start.Header().Get("Location"))
	if loc.Path != "/auth/signin" || loc.Query().Get("frontend_url") != "https://kp.example.com" {
		t.Fatalf("start redirected to %s", loc)
	}
	state := loc.Query().Get("from")
	sc := cookie(start, stateCookieName)
	if sc == nil || !sc.HttpOnly || !sc.Secure {
		t.Fatalf("state cookie missing or not HttpOnly+Secure: %+v", sc)
	}
	return do(h, http.MethodGet, "/auth/callback?"+param+"&redirect="+state, func(r *http.Request) { r.AddCookie(sc) })
}

func TestOpsAPILoginFlow(t *testing.T) {
	ops := fakeOpsAPI(t).URL
	h := testAuthHandler(t, ops)

	// A page load without a session goes to the sign-in page, not a Basic prompt.
	rec := do(h, http.MethodGet, "/dashboard/?x=1", func(r *http.Request) { r.Header.Set("Accept", "text/html") })
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/auth/login?next=%2Fdashboard%2F%3Fx%3D1" {
		t.Fatalf("page load: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	// An API call gets a 401 without WWW-Authenticate.
	rec = do(h, http.MethodGet, "/api/v1/clusters", func(r *http.Request) { r.Header.Set("Accept", "text/html") })
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") != "" || rec.Header().Get("X-KubePilot-Login") != "/auth/login" {
		t.Fatalf("api: %d www-auth=%q", rec.Code, rec.Header().Get("WWW-Authenticate"))
	}
	// The login page itself is public.
	if rec = do(h, http.MethodGet, "/auth/login", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Sign in with OpsAPI") {
		t.Fatalf("login page: %d", rec.Code)
	}
	// The sign-in form redirects to OpsAPI, so the CSP must allow it as a form target.
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "form-action 'self' "+ops+";") {
		t.Fatalf("login page CSP does not allow OpsAPI as a form target: %q", csp)
	}

	// Successful sign-in: session cookie, back to where they were going.
	rec = signIn(t, h, "good", "/dashboard/?x=1")
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/dashboard/?x=1" {
		t.Fatalf("callback: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	sess := cookie(rec, sessionCookieName)
	if sess == nil || !sess.HttpOnly || !sess.Secure || sess.SameSite != http.SameSiteLaxMode {
		t.Fatalf("session cookie: %+v", sess)
	}
	rec = do(h, http.MethodGet, "/api/v1/clusters", func(r *http.Request) { r.AddCookie(sess) })
	if rec.Code != http.StatusOK || rec.Body.String() != "app" {
		t.Fatalf("with session: %d", rec.Code)
	}
	rec = do(h, http.MethodGet, "/auth/session", func(r *http.Request) { r.AddCookie(sess) })
	if !strings.Contains(rec.Body.String(), `"email":"ops@example.com"`) {
		t.Fatalf("session: %s", rec.Body.String())
	}

	// Logout clears the cookie and signs out of OpsAPI too.
	rec = do(h, http.MethodGet, "/auth/logout", func(r *http.Request) { r.AddCookie(sess) })
	if c := cookie(rec, sessionCookieName); c == nil || c.MaxAge >= 0 {
		t.Fatalf("logout did not clear the cookie: %+v", c)
	}
	if !strings.HasSuffix(rec.Header().Get("Location"), "/auth/signout?frontend_url=https%3A%2F%2Fkp.example.com") {
		t.Fatalf("logout redirect: %q", rec.Header().Get("Location"))
	}

	// Basic credentials still work for API clients (the iOS app).
	rec = do(h, http.MethodGet, "/api/v1/clusters", func(r *http.Request) { r.SetBasicAuth("admin", "pw") })
	if rec.Code != http.StatusOK {
		t.Fatalf("basic: %d", rec.Code)
	}
}

func TestOpsAPILoginRefusals(t *testing.T) {
	h := testAuthHandler(t, fakeOpsAPI(t).URL)
	for _, tc := range []struct{ token, want string }{
		{"other", "not allowed"},
		{"suspended-member", "not allowed"},
		{"inactive", "did not accept"},
		{"forged", "did not accept"},
	} {
		rec := signIn(t, h, tc.token, "/")
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), tc.want) || cookie(rec, sessionCookieName) != nil {
			t.Errorf("token %q: %d, cookie=%v, body=%s", tc.token, rec.Code, cookie(rec, sessionCookieName), rec.Body.String())
		}
	}

	// A callback that wasn't started here (no state cookie / wrong state) is refused.
	rec := do(h, http.MethodGet, "/auth/callback?token=good&redirect=abc", nil)
	if rec.Code != http.StatusForbidden || cookie(rec, sessionCookieName) != nil {
		t.Fatalf("no state: %d", rec.Code)
	}
	start := do(h, http.MethodGet, "/auth/start", nil)
	rec = do(h, http.MethodGet, "/auth/callback?token=good&redirect=wrong", func(r *http.Request) {
		r.AddCookie(cookie(start, stateCookieName))
	})
	if rec.Code != http.StatusForbidden || cookie(rec, sessionCookieName) != nil {
		t.Fatalf("wrong state: %d", rec.Code)
	}

	// Off-site "next" values fall back to "/".
	for _, next := range []string{"https://evil.example", "//evil.example", "/\\evil.example", "/auth/logout"} {
		if got := safeNext(next); got != "/" {
			t.Errorf("safeNext(%q) = %q", next, got)
		}
	}
}

func TestOpsAPISessionCookie(t *testing.T) {
	a, err := newOpsAPIAuth(OpsAPIAuthConfig{URL: "https://ops", PublicURL: "http://localhost:8383",
		AllowedEmails: []string{"ops@example.com"}, SessionSecret: "k", SessionTTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	a.now = func() time.Time { return now }
	value := a.newSession("ops@example.com", "email")
	req := func(v string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: v})
		return r
	}
	if a.sessionEmail(req(value)) != "ops@example.com" {
		t.Fatal("valid session refused")
	}
	if a.sessionEmail(req(value+"0")) != "" || a.sessionEmail(req("x"+value)) != "" {
		t.Fatal("tampered session accepted")
	}
	if a.sessionEmail(req(a.newSession("someone@example.com", "email"))) != "" {
		t.Fatal("session for an email off the allowlist accepted")
	}
	if a.sessionEmail(req(a.newSession("dev@example.com", "namespace:gone"))) != "" ||
		a.sessionEmail(req(a.newSession("dev@example.com", "role:gone"))) != "" ||
		a.sessionEmail(req(a.newSession("dev@example.com", "bogus"))) != "" {
		t.Fatal("session whose group/role is no longer allowed accepted")
	}
	now = now.Add(2 * time.Hour)
	if a.sessionEmail(req(value)) != "" {
		t.Fatal("expired session accepted")
	}
	if a.secure {
		t.Fatal("cookies must not be Secure on an http public URL")
	}
}

func TestValidateAuthConfig(t *testing.T) {
	if err := ValidateAuthConfig(AuthConfig{Enabled: true, OpsAPI: OpsAPIAuthConfig{URL: "https://ops", PublicURL: "https://kp"}}); err == nil {
		t.Error("OpsAPI login without an allowlist must be refused")
	}
	if err := ValidateAuthConfig(AuthConfig{Enabled: true, OpsAPI: OpsAPIAuthConfig{URL: "https://ops", AllowedEmails: []string{"a@b"}}}); err == nil {
		t.Error("OpsAPI login without a public URL must be refused")
	}
	if err := ValidateAuthConfig(AuthConfig{Enabled: true}); err == nil {
		t.Error("auth with no method must be refused")
	}
	if err := ValidateAuthConfig(AuthConfig{Enabled: true, OpsAPI: OpsAPIAuthConfig{URL: "https://ops", PublicURL: "https://kp", AllowedEmails: []string{"a@b"}}}); err != nil {
		t.Errorf("valid OpsAPI-only config refused: %v", err)
	}
}

func TestOpsAPIGroupsAndRoles(t *testing.T) {
	h := testAuthHandler(t, fakeOpsAPI(t).URL)
	for _, tc := range []struct{ token, email string }{
		{"team", "dev@example.com"},        // active member of an allowed namespace (case-insensitive slug)
		{"admin-role", "boss@example.com"}, // holds an allowed OpsAPI role
	} {
		rec := signIn(t, h, tc.token, "/")
		sess := cookie(rec, sessionCookieName)
		if rec.Code != http.StatusFound || sess == nil {
			t.Fatalf("%s: %d %s", tc.token, rec.Code, rec.Body.String())
		}
		rec = do(h, http.MethodGet, "/auth/session", func(r *http.Request) { r.AddCookie(sess) })
		if !strings.Contains(rec.Body.String(), tc.email) {
			t.Errorf("%s: session %s", tc.token, rec.Body.String())
		}
	}
}

func TestOpsAPIGrantRevokedWithConfig(t *testing.T) {
	base := OpsAPIAuthConfig{URL: "https://ops", PublicURL: "https://kp", SessionSecret: "k",
		AllowedNamespaces: []string{"platform-team"}}
	a, err := newOpsAPIAuth(base)
	if err != nil {
		t.Fatal(err)
	}
	value := a.newSession("dev@example.com", a.grantFor(opsapiIdentity{Email: "dev@example.com", Namespaces: []string{"platform-team"}}))
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: value})
	if a.sessionEmail(r) != "dev@example.com" {
		t.Fatal("group session refused")
	}
	// Same key, group removed from the config (a restart with a new allowlist).
	base.AllowedNamespaces = nil
	base.AllowedEmails = []string{"ops@example.com"}
	b, _ := newOpsAPIAuth(base)
	if b.sessionEmail(r) != "" {
		t.Fatal("session survived its group being removed from the allowlist")
	}
}

// A long OpsAPI token arrives as a one-time login_code, redeemed server-side.
func TestOpsAPILoginCode(t *testing.T) {
	h := testAuthHandler(t, fakeOpsAPI(t).URL)
	rec := signInWith(t, h, "login_code=code-good", "/dashboard/")
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/dashboard/" || cookie(rec, sessionCookieName) == nil {
		t.Fatalf("login_code: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	rec = signInWith(t, h, "login_code=used-or-bad", "/dashboard/")
	if rec.Code == http.StatusFound || !strings.Contains(rec.Body.String(), "expired") {
		t.Fatalf("bad login_code: %d %s", rec.Code, rec.Body.String())
	}
}
