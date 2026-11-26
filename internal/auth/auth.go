// Package auth implements Orca's single-user login: a constant-time credential check and an
// HMAC-signed session cookie that carries only an expiry time.
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// CookieName is the session cookie's name. Over HTTPS it gains the "__Host-" prefix, which makes
// browsers refuse the cookie unless it is Secure, has Path=/ and carries no Domain, so a
// subdomain or an insecure sibling site can't plant or overwrite it.
const CookieName = "sid"

type Manager struct {
	username string
	password string
	secret   []byte
	ttl      time.Duration
	secure   bool
	now      func() time.Time
}

// New builds a Manager. The signing key is derived from the secret and the credentials together, so
// changing the username or password signs everyone out, including any stolen cookie.
func New(username, password string, secret []byte, ttl time.Duration, secure bool) *Manager {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("orca/session/v1\x00" + username + "\x00" + password))
	return &Manager{username: username, password: password, secret: mac.Sum(nil), ttl: ttl, secure: secure, now: time.Now}
}

func (m *Manager) cookieName() string {
	if m.secure {
		return "__Host-" + CookieName
	}
	return CookieName
}

// CheckCredentials compares both fields before deciding, so a wrong username takes as long as a
// wrong password. Hashing first means the comparison always sees equal-length inputs.
func (m *Manager) CheckCredentials(username, password string) bool {
	userOK := same(username, m.username)
	passOK := same(password, m.password)
	return userOK && passOK
}

func same(a, b string) bool {
	da, db := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(da[:], db[:]) == 1
}

func (m *Manager) sign(payload string) string {
	mac := hmac.New(sha256.New, m.secret)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// token is "<expiry unix millis>.<signature>". The expiry is not secret; the signature is what
// makes it trustworthy.
func (m *Manager) token() string {
	expires := strconv.FormatInt(m.now().Add(m.ttl).UnixMilli(), 10)
	return expires + "." + m.sign(expires)
}

func (m *Manager) validToken(token string) bool {
	expires, sig, ok := strings.Cut(token, ".")
	if !ok {
		return false
	}
	if !hmac.Equal([]byte(sig), []byte(m.sign(expires))) {
		return false
	}
	ms, err := strconv.ParseInt(expires, 10, 64)
	return err == nil && ms > m.now().UnixMilli()
}

// Issue sets a fresh session cookie.
func (m *Manager) Issue(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     m.cookieName(),
		Value:    m.token(),
		Path:     "/",
		MaxAge:   int(m.ttl.Seconds()),
		HttpOnly: true,
		Secure:   m.secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// Clear removes the session cookie.
func (m *Manager) Clear(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     m.cookieName(),
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   m.secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// Valid reports whether the request carries a genuine, unexpired session cookie.
func (m *Manager) Valid(r *http.Request) bool {
	c, err := r.Cookie(m.cookieName())
	return err == nil && m.validToken(c.Value)
}

// Require wraps next so that only signed-in requests reach it. Everyone else is sent to /login:
// htmx requests get an HX-Redirect header (a plain 303 would be followed by XHR and swapped into
// the page), and ordinary requests get a 303.
func (m *Manager) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m.Valid(r) {
			next.ServeHTTP(w, r)
			return
		}
		Redirect(w, r, "/login")
	})
}

// Redirect sends the client to url, using HX-Redirect for htmx requests.
func Redirect(w http.ResponseWriter, r *http.Request, url string) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", url)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, url, http.StatusSeeOther)
}
