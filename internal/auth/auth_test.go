package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newManager() *Manager {
	return New("me", "pw", []byte(strings.Repeat("s", 32)), time.Hour, false)
}

func TestCheckCredentials(t *testing.T) {
	m := newManager()
	cases := []struct {
		user, pass string
		want       bool
	}{
		{"me", "pw", true},
		{"me", "wrong", false},
		{"other", "pw", false},
		{"", "", false},
	}
	for _, c := range cases {
		if got := m.CheckCredentials(c.user, c.pass); got != c.want {
			t.Errorf("CheckCredentials(%q, %q) = %v, want %v", c.user, c.pass, got, c.want)
		}
	}
}

func TestTokenValidTamperedExpired(t *testing.T) {
	m := newManager()
	tok := m.token()
	if !m.validToken(tok) {
		t.Fatal("fresh token should be valid")
	}

	// Tampered signature.
	if m.validToken(tok[:len(tok)-2] + "xx") {
		t.Error("tampered signature accepted")
	}
	// Extending the expiry without re-signing.
	_, sig, _ := strings.Cut(tok, ".")
	if m.validToken("99999999999999." + sig) {
		t.Error("forged expiry accepted")
	}
	// Signed by a different secret.
	other := New("me", "pw", []byte(strings.Repeat("z", 32)), time.Hour, false)
	if m.validToken(other.token()) {
		t.Error("token from another secret accepted")
	}
	// Garbage.
	for _, bad := range []string{"", "nodot", ".", "a.b"} {
		if m.validToken(bad) {
			t.Errorf("garbage %q accepted", bad)
		}
	}
	// Expired.
	m.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if m.validToken(tok) {
		t.Error("expired token accepted")
	}
}

func TestIssueSetsHardenedCookie(t *testing.T) {
	m := New("me", "pw", []byte(strings.Repeat("s", 32)), 90*24*time.Hour, true)
	rec := httptest.NewRecorder()
	m.Issue(rec)
	c := rec.Result().Cookies()[0]
	if c.Name != "__Host-sid" || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		t.Errorf("cookie not hardened: %+v", c)
	}
	if c.MaxAge != 90*24*3600 {
		t.Errorf("MaxAge = %d", c.MaxAge)
	}

	// The issued cookie round-trips through Valid.
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(c)
	if !m.Valid(req) {
		t.Error("issued cookie not valid")
	}
}

func TestRequireRedirects(t *testing.T) {
	m := newManager()
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("secret")) })
	h := m.Require(ok)

	// Plain navigation: 303 to /login.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Errorf("plain: code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}

	// htmx: HX-Redirect, and the body must not leak.
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("HX-Request", "true")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("HX-Redirect") != "/login" || strings.Contains(rec.Body.String(), "secret") {
		t.Errorf("htmx: hx-redirect=%q body=%q", rec.Header().Get("HX-Redirect"), rec.Body.String())
	}

	// Tampered cookie is rejected.
	req = httptest.NewRequest("GET", "/", nil)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: "123.forged"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Errorf("tampered cookie: code=%d", rec.Code)
	}

	// Valid cookie passes through.
	rec = httptest.NewRecorder()
	m.Issue(rec)
	req = httptest.NewRequest("GET", "/", nil)
	req.AddCookie(rec.Result().Cookies()[0])
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Body.String() != "secret" {
		t.Errorf("valid: code=%d body=%q", rec.Code, rec.Body.String())
	}
}

func TestPlainHTTPCookieHasNoHostPrefix(t *testing.T) {
	rec := httptest.NewRecorder()
	newManager().Issue(rec) // secure=false, e.g. local development over http
	if name := rec.Result().Cookies()[0].Name; name != "sid" {
		t.Errorf("cookie name = %q, want sid (the __Host- prefix needs Secure)", name)
	}
}

func TestChangingCredentialsEndsSessions(t *testing.T) {
	secret := []byte(strings.Repeat("s", 32))
	old := New("me", "old-password", secret, time.Hour, false)
	tok := old.token()
	if !old.validToken(tok) {
		t.Fatal("token should be valid for the manager that issued it")
	}
	if New("me", "new-password", secret, time.Hour, false).validToken(tok) {
		t.Error("a session survived a password change")
	}
	if New("someone", "old-password", secret, time.Hour, false).validToken(tok) {
		t.Error("a session survived a username change")
	}
}
