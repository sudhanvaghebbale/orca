package auth

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func plainHTTP(*http.Request) bool { return false }
func viaTLS(r *http.Request) bool  { return r.TLS != nil }
func hour() time.Duration          { return time.Hour }
func key(b byte) []byte            { return bytes.Repeat([]byte{b}, 32) }

func newManager() *Manager {
	m := New(hour, plainHTTP)
	m.SetKey(key('s'))
	return m
}

func issue(t *testing.T, m *Manager, r *http.Request) *http.Cookie {
	t.Helper()
	rec := httptest.NewRecorder()
	m.Issue(rec, r)
	cs := rec.Result().Cookies()
	if len(cs) != 1 {
		t.Fatalf("issued %d cookies", len(cs))
	}
	return cs[0]
}

func TestTokenValidTamperedExpired(t *testing.T) {
	m := newManager()
	tok, _ := m.token()
	if !m.validToken(tok) {
		t.Fatal("fresh token should be valid")
	}
	if m.validToken(tok[:len(tok)-2] + "xx") {
		t.Error("tampered signature accepted")
	}
	_, sig, _ := strings.Cut(tok, ".")
	if m.validToken("99999999999999." + sig) {
		t.Error("forged expiry accepted")
	}
	other := New(hour, plainHTTP)
	other.SetKey(key('z'))
	if otherTok, _ := other.token(); m.validToken(otherTok) {
		t.Error("token from another key accepted")
	}
	for _, bad := range []string{"", "nodot", ".", "a.b"} {
		if m.validToken(bad) {
			t.Errorf("garbage %q accepted", bad)
		}
	}
	m.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if m.validToken(tok) {
		t.Error("expired token accepted")
	}
}

func TestNothingIsValidWithoutAKey(t *testing.T) {
	m := New(hour, plainHTTP)
	if _, ok := m.token(); ok {
		t.Error("token minted without a key")
	}
	rec := httptest.NewRecorder()
	m.Issue(rec, httptest.NewRequest("GET", "/", nil))
	if len(rec.Result().Cookies()) != 0 {
		t.Error("cookie issued without a key")
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: "99999999999999."})
	if m.Valid(req) {
		t.Error("empty signature accepted while locked")
	}
}

func TestNewKeyEndsSessions(t *testing.T) {
	m := newManager()
	c := issue(t, m, httptest.NewRequest("GET", "/", nil))
	m.SetKey(key('n'))
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(c)
	if m.Valid(req) {
		t.Error("a session survived a key change")
	}
}

func TestHTTPSCookieIsHardened(t *testing.T) {
	m := New(func() time.Duration { return 90 * 24 * time.Hour }, viaTLS)
	m.SetKey(key('s'))
	r := httptest.NewRequest("GET", "https://orca.example/", nil)
	c := issue(t, m, r)
	if c.Name != "__Host-sid" || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		t.Errorf("cookie not hardened: %+v", c)
	}
	if c.MaxAge != 90*24*3600 {
		t.Errorf("MaxAge = %d", c.MaxAge)
	}
	req := httptest.NewRequest("GET", "https://orca.example/", nil)
	req.AddCookie(c)
	if !m.Valid(req) {
		t.Error("issued cookie not valid")
	}
	// The same cookie name over plain HTTP isn't looked at.
	plain := httptest.NewRequest("GET", "http://orca.example/", nil)
	plain.AddCookie(c)
	if m.Valid(plain) {
		t.Error("__Host- cookie accepted over plain HTTP")
	}
}

func TestPlainHTTPCookieHasNoHostPrefix(t *testing.T) {
	c := issue(t, newManager(), httptest.NewRequest("GET", "/", nil))
	if c.Name != "sid" || c.Secure {
		t.Errorf("cookie = %+v, want plain sid (the __Host- prefix needs Secure)", c)
	}
}

func TestTTLIsReadAtIssue(t *testing.T) {
	ttl := time.Hour
	m := New(func() time.Duration { return ttl }, plainHTTP)
	m.SetKey(key('s'))
	ttl = 48 * time.Hour
	if c := issue(t, m, httptest.NewRequest("GET", "/", nil)); c.MaxAge != 48*3600 {
		t.Errorf("MaxAge = %d", c.MaxAge)
	}
}

func TestClearAndRedirect(t *testing.T) {
	rec := httptest.NewRecorder()
	newManager().Clear(rec, httptest.NewRequest("GET", "/", nil))
	if c := rec.Result().Cookies()[0]; c.Name != CookieName || c.MaxAge >= 0 {
		t.Errorf("clear: %+v", c)
	}

	rec = httptest.NewRecorder()
	Redirect(rec, httptest.NewRequest("GET", "/", nil), "/login")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Errorf("plain: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("HX-Request", "true")
	rec = httptest.NewRecorder()
	Redirect(rec, req, "/login")
	if rec.Code != http.StatusNoContent || rec.Header().Get("HX-Redirect") != "/login" {
		t.Errorf("htmx: %d %q", rec.Code, rec.Header().Get("HX-Redirect"))
	}
}
