// Package auth implements Orca's session cookie: HMAC-signed, carrying only an expiry time.
//
// The signing key is derived from the database key (see vault.SessionKey), so there is no key until
// the library is unlocked, and none is ever written to disk. Checking passwords is the vault's job.
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// CookieName is the session cookie's name. Over HTTPS it gains the "__Host-" prefix, which makes
// browsers refuse the cookie unless it is Secure, has Path=/ and carries no Domain, so a
// subdomain or an insecure sibling site can't plant or overwrite it.
const CookieName = "sid"

type Manager struct {
	mu  sync.RWMutex
	key []byte // nil while locked: no cookie is valid then

	ttl    func() time.Duration
	secure func(*http.Request) bool
	now    func() time.Time
}

// New builds a Manager with no key. ttl is read whenever a cookie is issued, so a changed setting
// applies to the next sign-in. secure reports whether a request arrived over HTTPS; cookies are
// then marked Secure and get the __Host- prefix.
func New(ttl func() time.Duration, secure func(*http.Request) bool) *Manager {
	return &Manager{ttl: ttl, secure: secure, now: time.Now}
}

// SetKey installs the signing key. A different key invalidates every cookie signed with the old one.
func (m *Manager) SetKey(key []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.key = append([]byte(nil), key...)
}

func cookieName(secure bool) string {
	if secure {
		return "__Host-" + CookieName
	}
	return CookieName
}

func (m *Manager) sign(payload string) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.key == nil {
		return "", false
	}
	mac := hmac.New(sha256.New, m.key)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), true
}

// token is "<expiry unix millis>.<signature>". The expiry is not secret; the signature is what
// makes it trustworthy.
func (m *Manager) token() (string, bool) {
	expires := strconv.FormatInt(m.now().Add(m.ttl()).UnixMilli(), 10)
	sig, ok := m.sign(expires)
	return expires + "." + sig, ok
}

func (m *Manager) validToken(token string) bool {
	expires, sig, ok := strings.Cut(token, ".")
	if !ok {
		return false
	}
	want, ok := m.sign(expires)
	if !ok || !hmac.Equal([]byte(sig), []byte(want)) {
		return false
	}
	ms, err := strconv.ParseInt(expires, 10, 64)
	return err == nil && ms > m.now().UnixMilli()
}

// Issue sets a fresh session cookie. It does nothing while there is no key.
func (m *Manager) Issue(w http.ResponseWriter, r *http.Request) {
	tok, ok := m.token()
	if !ok {
		return
	}
	secure := m.secure(r)
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName(secure),
		Value:    tok,
		Path:     "/",
		MaxAge:   int(m.ttl().Seconds()),
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// Clear removes the session cookie.
func (m *Manager) Clear(w http.ResponseWriter, r *http.Request) {
	secure := m.secure(r)
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName(secure),
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// Valid reports whether the request carries a genuine, unexpired session cookie.
func (m *Manager) Valid(r *http.Request) bool {
	c, err := r.Cookie(cookieName(m.secure(r)))
	return err == nil && m.validToken(c.Value)
}

// Redirect sends the client to url, using HX-Redirect for htmx requests (a plain 303 would be
// followed by XHR and swapped into the page).
func Redirect(w http.ResponseWriter, r *http.Request, url string) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", url)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, url, http.StatusSeeOther)
}
