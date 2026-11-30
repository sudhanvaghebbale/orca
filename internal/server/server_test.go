package server

import (
	"database/sql"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/sudhanva/orca/internal/auth"
	"github.com/sudhanva/orca/internal/config"
	"github.com/sudhanva/orca/internal/library"
	"github.com/sudhanva/orca/internal/photos"
	"github.com/sudhanva/orca/web"
)

const (
	testPassword = "test password 1"
	// Real installs use 600,000 PBKDF2 rounds; tests don't need to wait for them.
	testIterations = 1000
)

func testSettings() config.Settings {
	return config.Settings{SessionDays: 1, ThumbSize: 200, MaxUploadMB: 10}
}

// newTestServer builds the real handler. dev=true reads ./web from disk, dev=false uses the
// embedded copy, so both asset paths get exercised.
func newTestServer(t *testing.T, dev bool) http.Handler {
	return newTestEnv(t, dev, nil).h
}

// testEnv exposes what tests need to look behind the HTTP interface.
type testEnv struct {
	h       http.Handler
	s       *Server
	db      *sql.DB
	paths   config.Paths
	uploads string
}

// newTestEnv returns a server whose library is set up (user "me", testPassword) and unlocked, as
// after a first sign-in. tweak adjusts the settings.
func newTestEnv(t *testing.T, dev bool, tweak func(*config.Settings)) testEnv {
	t.Helper()
	e := newBareEnv(t, dev, tweak)
	lib, err := library.Setup(e.paths, "me", testPassword, testIterations)
	if err != nil {
		t.Fatal(err)
	}
	e.s.mu.Lock()
	e.s.adopt(lib)
	e.s.mu.Unlock()
	e.db = lib.DB
	return e
}

// newBareEnv returns a server over an empty data folder: no library yet.
func newBareEnv(t *testing.T, dev bool, tweak func(*config.Settings)) testEnv {
	t.Helper()
	return newEnvAt(t, config.Paths{Dir: t.TempDir()}, dev, tweak)
}

// newEnvAt starts a server over an existing data folder, as after a restart.
func newEnvAt(t *testing.T, paths config.Paths, dev bool, tweak func(*config.Settings)) testEnv {
	t.Helper()
	settings := testSettings()
	if tweak != nil {
		tweak(&settings)
	}
	store, err := photos.NewStore(paths.Uploads())
	if err != nil {
		t.Fatal(err)
	}
	var assets fs.FS = web.FS
	if dev {
		assets = os.DirFS("../../web")
	}
	s, err := New(Options{Paths: paths, Settings: config.Memory(settings), Store: store, Assets: assets, Dev: dev, Iterations: testIterations})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	s.loginFailDelay = 0
	h, err := s.Handler()
	if err != nil {
		t.Fatal(err)
	}
	return testEnv{h: h, s: s, paths: paths, uploads: paths.Uploads()}
}

func do(h http.Handler, method, target string, form url.Values, mutate ...func(*http.Request)) *httptest.ResponseRecorder {
	var req *http.Request
	if form != nil {
		req = httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	for _, m := range mutate {
		m(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func htmx(r *http.Request) { r.Header.Set("HX-Request", "true") }

func loginCookie(t *testing.T, h http.Handler) *http.Cookie {
	t.Helper()
	rec := do(h, "POST", "/login", url.Values{"username": {"me"}, "password": {testPassword}})
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.CookieName {
			return c
		}
	}
	t.Fatal("login did not set a session cookie")
	return nil
}

func withCookie(c *http.Cookie) func(*http.Request) {
	return func(r *http.Request) { r.AddCookie(c) }
}

func forBothAssetSources(t *testing.T, fn func(t *testing.T, h http.Handler)) {
	for name, dev := range map[string]bool{"embedded": false, "dev-disk": true} {
		t.Run(name, func(t *testing.T) { fn(t, newTestServer(t, dev)) })
	}
}

func TestUnauthenticatedRequestsRedirectToLogin(t *testing.T) {
	forBothAssetSources(t, func(t *testing.T, h http.Handler) {
		for _, path := range []string{"/", "/nonexistent", "/photos/1/thumb.jpg"} {
			rec := do(h, "GET", path, nil)
			if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
				t.Errorf("GET %s: code=%d loc=%q", path, rec.Code, rec.Header().Get("Location"))
			}
		}
		rec := do(h, "POST", "/logout", nil)
		if rec.Code != http.StatusSeeOther {
			t.Errorf("POST /logout unauthenticated: code=%d", rec.Code)
		}
		rec = do(h, "GET", "/", nil, htmx)
		if rec.Header().Get("HX-Redirect") != "/login" {
			t.Errorf("htmx: HX-Redirect=%q", rec.Header().Get("HX-Redirect"))
		}
	})
}

func TestStaticAssetsArePublic(t *testing.T) {
	forBothAssetSources(t, func(t *testing.T, h http.Handler) {
		for path, wantType := range map[string]string{
			"/static/styles.css":  "text/css",
			"/static/htmx.min.js": "javascript",
			"/static/app.js":      "javascript",
		} {
			rec := do(h, "GET", path, nil)
			if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Type"), wantType) {
				t.Errorf("GET %s: code=%d type=%q", path, rec.Code, rec.Header().Get("Content-Type"))
			}
		}
		if rec := do(h, "GET", "/static/missing.css", nil); rec.Code != 404 {
			t.Errorf("missing static: code=%d", rec.Code)
		}
	})
}

func TestLoginPageAndFailure(t *testing.T) {
	forBothAssetSources(t, func(t *testing.T, h http.Handler) {
		rec := do(h, "GET", "/login", nil)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `name="password"`) {
			t.Fatalf("login page: code=%d", rec.Code)
		}

		bad := url.Values{"username": {"me"}, "password": {"nope"}}

		// Plain form post: full page, 401, username preserved, no cookie.
		rec = do(h, "POST", "/login", bad)
		if rec.Code != 401 || !strings.Contains(rec.Body.String(), "Wrong username or password") ||
			!strings.Contains(rec.Body.String(), `value="me"`) || len(rec.Result().Cookies()) != 0 {
			t.Errorf("plain failure: code=%d cookies=%v", rec.Code, rec.Result().Cookies())
		}

		// htmx: 200 with just the form fragment.
		rec = do(h, "POST", "/login", bad, htmx)
		body := rec.Body.String()
		if rec.Code != 200 || !strings.Contains(body, "Wrong username or password") || strings.Contains(body, "<html") {
			t.Errorf("htmx failure: code=%d body=%q", rec.Code, body)
		}
	})
}

func TestLoginLogoutFlow(t *testing.T) {
	forBothAssetSources(t, func(t *testing.T, h http.Handler) {
		rec := do(h, "POST", "/login", url.Values{"username": {"me"}, "password": {testPassword}})
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
			t.Fatalf("login: code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
		cookie := loginCookie(t, h)

		rec = do(h, "GET", "/", nil, withCookie(cookie))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "No memories yet") {
			t.Errorf("home: code=%d", rec.Code)
		}

		// Already signed in: the login page bounces to home.
		rec = do(h, "GET", "/login", nil, withCookie(cookie))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
			t.Errorf("login while signed in: code=%d", rec.Code)
		}

		// Unknown paths 404 once signed in.
		if rec = do(h, "GET", "/nope", nil, withCookie(cookie)); rec.Code != 404 {
			t.Errorf("signed-in unknown path: code=%d", rec.Code)
		}

		rec = do(h, "POST", "/logout", nil, withCookie(cookie))
		var cleared bool
		for _, c := range rec.Result().Cookies() {
			if c.Name == auth.CookieName && c.MaxAge < 0 {
				cleared = true
			}
		}
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" || !cleared {
			t.Errorf("logout: code=%d cleared=%v", rec.Code, cleared)
		}
	})
}

func TestHTMXLoginSuccessRedirects(t *testing.T) {
	h := newTestServer(t, false)
	rec := do(h, "POST", "/login", url.Values{"username": {"me"}, "password": {testPassword}}, htmx)
	if rec.Code != http.StatusNoContent || rec.Header().Get("HX-Redirect") != "/" || len(rec.Result().Cookies()) == 0 {
		t.Errorf("code=%d hx-redirect=%q cookies=%d", rec.Code, rec.Header().Get("HX-Redirect"), len(rec.Result().Cookies()))
	}
}

func TestCrossOriginPostsRejected(t *testing.T) {
	h := newTestServer(t, false)
	form := url.Values{"username": {"me"}, "password": {testPassword}}

	for name, mutate := range map[string]func(*http.Request){
		"evil Origin":          func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") },
		"Sec-Fetch cross-site": func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
	} {
		rec := do(h, "POST", "/login", form, mutate)
		if rec.Code != http.StatusForbidden || len(rec.Result().Cookies()) != 0 {
			t.Errorf("%s: code=%d cookies=%d", name, rec.Code, len(rec.Result().Cookies()))
		}
	}

	// Same-origin browsers and header-less clients still work.
	same := func(r *http.Request) { r.Header.Set("Origin", "http://example.com") }
	if rec := do(h, "POST", "/login", form, same); rec.Code != http.StatusSeeOther {
		t.Errorf("same-origin login: code=%d", rec.Code)
	}
}

func TestTamperedCookieRejected(t *testing.T) {
	h := newTestServer(t, false)
	rec := do(h, "GET", "/", nil, withCookie(&http.Cookie{Name: auth.CookieName, Value: "99999999999999.forged"}))
	if rec.Code != http.StatusSeeOther {
		t.Errorf("code=%d", rec.Code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	h := newTestServer(t, false)
	rec := do(h, "GET", "/login", nil)
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers: csp=%q", csp)
	}
	if strings.Contains(rec.Body.String(), " style=") || strings.Contains(rec.Body.String(), "<script>") {
		t.Error("login page contains inline style/script that the CSP would block")
	}
}
