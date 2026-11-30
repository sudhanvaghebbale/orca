package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/sudhanva/orca/internal/config"
)

func TestSecurityHeadersOnEveryResponse(t *testing.T) {
	h := newTestServer(t, false)
	for _, path := range []string{"/login", "/static/styles.css", "/nope"} {
		rec := do(h, "GET", path, nil)
		for name, want := range map[string]string{
			"X-Content-Type-Options":       "nosniff",
			"X-Frame-Options":              "DENY",
			"Cross-Origin-Opener-Policy":   "same-origin",
			"Cross-Origin-Resource-Policy": "same-origin",
		} {
			if got := rec.Header().Get(name); got != want {
				t.Errorf("%s %s = %q, want %q", path, name, got, want)
			}
		}
		if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "object-src 'none'") ||
			!strings.Contains(rec.Header().Get("Permissions-Policy"), "geolocation=()") {
			t.Errorf("%s: CSP or Permissions-Policy missing", path)
		}
		if rec.Header().Get("Strict-Transport-Security") != "" {
			t.Errorf("%s: HSTS sent over plain HTTP", path)
		}
	}
}

func TestHSTSOnlyWithHTTPS(t *testing.T) {
	e := newTestEnv(t, false, nil)
	hsts := func(r *http.Request) string {
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, r)
		return rec.Header().Get("Strict-Transport-Security")
	}
	if got := hsts(httptest.NewRequest("GET", "https://orca.example/login", nil)); !strings.HasPrefix(got, "max-age=") {
		t.Errorf("HTTPS: HSTS = %q", got)
	}
	// X-Forwarded-Proto counts only from a trusted proxy.
	forwarded := httptest.NewRequest("GET", "/login", nil)
	forwarded.Header.Set("X-Forwarded-Proto", "https")
	if got := hsts(forwarded); got != "" {
		t.Errorf("untrusted X-Forwarded-Proto: HSTS = %q", got)
	}
	trusted := newTestEnv(t, false, func(c *config.Settings) { c.TrustProxy = true })
	rec := httptest.NewRecorder()
	trusted.h.ServeHTTP(rec, forwarded)
	if got := rec.Header().Get("Strict-Transport-Security"); !strings.HasPrefix(got, "max-age=") {
		t.Errorf("trusted X-Forwarded-Proto: HSTS = %q", got)
	}
}

func TestHTTPSSignInGetsHardenedCookie(t *testing.T) {
	e := newTestEnv(t, false, nil)
	req := httptest.NewRequest("POST", "https://orca.example/login", strings.NewReader(url.Values{"username": {"me"}, "password": {testPassword}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	cs := rec.Result().Cookies()
	if len(cs) != 1 || cs[0].Name != "__Host-sid" || !cs[0].Secure {
		t.Fatalf("cookies = %+v", cs)
	}
	home := httptest.NewRequest("GET", "https://orca.example/", nil)
	home.AddCookie(cs[0])
	rec = httptest.NewRecorder()
	e.h.ServeHTTP(rec, home)
	if rec.Code != 200 {
		t.Errorf("home over HTTPS: %d", rec.Code)
	}
}

func TestPagesAreNotStoredButAssetsAndPhotosAreCached(t *testing.T) {
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)
	if got := do(e.h, "GET", "/", nil, withCookie(c)).Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("feed Cache-Control = %q, want no-store", got)
	}
	if got := do(e.h, "GET", "/login", nil).Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("login Cache-Control = %q, want no-store", got)
	}
	if got := do(e.h, "GET", "/static/fonts/LICENSE.txt", nil).Header().Get("Cache-Control"); !strings.Contains(got, "immutable") {
		t.Errorf("font Cache-Control = %q, want immutable", got)
	}
}

func TestStaticDirectoriesAreNotListed(t *testing.T) {
	h := newTestServer(t, false)
	for _, path := range []string{"/static/", "/static/fonts/", "/static/icons/"} {
		if rec := do(h, "GET", path, nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", path, rec.Code)
		}
	}
	if rec := do(h, "GET", "/static/styles.css", nil); rec.Code != 200 {
		t.Errorf("static file = %d", rec.Code)
	}
}

func TestLoginLockout(t *testing.T) {
	h := newTestServer(t, false)
	from := func(addr string) func(*http.Request) { return func(r *http.Request) { r.RemoteAddr = addr } }

	for i := 0; i < loginFailuresPerClient; i++ {
		if rec := do(h, "POST", "/login", url.Values{"username": {"me"}, "password": {"wrong"}}, from("203.0.113.9:5000")); rec.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d: code %d, want 401", i, rec.Code)
		}
	}

	// Locked out: even the right password is refused, and the client is told when to retry.
	rec := do(h, "POST", "/login", url.Values{"username": {"me"}, "password": {testPassword}}, from("203.0.113.9:5001"))
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" ||
		!strings.Contains(rec.Body.String(), "Too many failed attempts") || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("locked out: code=%d retry=%q cookies=%d", rec.Code, rec.Header().Get("Retry-After"), len(rec.Result().Cookies()))
	}
	// htmx swaps only 2xx, so the message arrives as a 200 fragment.
	rec = do(h, "POST", "/login", url.Values{"username": {"me"}, "password": {testPassword}}, from("203.0.113.9:5002"), htmx)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Too many failed attempts") {
		t.Errorf("htmx lockout: code=%d", rec.Code)
	}

	// A different client is unaffected.
	if rec := do(h, "POST", "/login", url.Values{"username": {"me"}, "password": {testPassword}}, from("198.51.100.4:5000")); rec.Code != http.StatusSeeOther {
		t.Errorf("other client: code %d, want 303", rec.Code)
	}
}

func TestLoginLockoutUsesForwardedAddressOnlyWhenTrusted(t *testing.T) {
	attempts := func(h http.Handler, xff func(i int) string) int {
		for i := 0; i < loginFailuresPerClient; i++ {
			do(h, "POST", "/login", url.Values{"username": {"me"}, "password": {"wrong"}}, func(r *http.Request) {
				r.RemoteAddr = "10.0.0.1:1234" // the proxy
				r.Header.Set("X-Forwarded-For", xff(i))
			})
		}
		return do(h, "POST", "/login", url.Values{"username": {"me"}, "password": {"wrong"}}, func(r *http.Request) {
			r.RemoteAddr = "10.0.0.1:1234"
			r.Header.Set("X-Forwarded-For", "forged-fresh, 192.0.2.7")
		}).Code
	}

	// Trusted: the proxy-appended (last) address is the client. A client can't dodge the limit by
	// inventing earlier entries.
	trusted := newTestEnv(t, false, func(c *config.Settings) { c.TrustProxy = true })
	if code := attempts(trusted.h, func(i int) string { return "spoofed-" + string(rune('a'+i)) + ", 192.0.2.7" }); code != http.StatusTooManyRequests {
		t.Errorf("trusted proxy: code %d, want 429", code)
	}

	// Not trusted: the header is ignored, so everyone behind the proxy shares one address.
	untrusted := newTestEnv(t, false, nil)
	if code := attempts(untrusted.h, func(i int) string { return "192.0.2." + string(rune('1'+i)) }); code != http.StatusTooManyRequests {
		t.Errorf("untrusted: code %d, want 429 (keyed by the connection address)", code)
	}
}

func TestTooManyPhotosInOneRequest(t *testing.T) {
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)
	var files []filePart
	for i := 0; i <= maxPhotosPerRequest; i++ {
		files = append(files, photoPart(t, "p.jpg", 8, 8))
	}
	rec := e.upload(t, c, "/new", url.Values{"caption": {"too many"}}, files)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "up to 40 photos") {
		t.Errorf("code=%d body=%.200s", rec.Code, rec.Body.String())
	}
}

func TestLANOnly(t *testing.T) {
	env := newTestEnv(t, false, func(c *config.Settings) { c.LANOnly = true })
	for remote, want := range map[string]int{
		"192.168.1.20:5000": http.StatusOK,
		"10.0.0.5:5000":     http.StatusOK,
		"172.20.0.1:5000":   http.StatusOK,
		"127.0.0.1:5000":    http.StatusOK,
		"[::1]:5000":        http.StatusOK,
		"[fd12::1]:5000":    http.StatusOK,
		"8.8.8.8:5000":      http.StatusForbidden,
		"192.0.2.1:5000":    http.StatusForbidden,
		"[2001:db8::1]:80":  http.StatusForbidden,
		"nonsense":          http.StatusForbidden,
	} {
		req := httptest.NewRequest("GET", "/login", nil)
		req.RemoteAddr = remote
		req.Header.Set("X-Forwarded-For", "192.168.1.1") // must be ignored
		rec := httptest.NewRecorder()
		env.h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("%s: got %d, want %d", remote, rec.Code, want)
		}
	}
}
