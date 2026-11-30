package server

import (
	"bytes"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/ncruces/go-sqlite3/driver"

	"github.com/sudhanva/orca/internal/auth"
	"github.com/sudhanva/orca/internal/config"
	"github.com/sudhanva/orca/internal/db"
)

func sessionCookie(t *testing.T, rec interface{ Result() *http.Response }) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.CookieName && c.MaxAge > 0 {
			return c
		}
	}
	t.Fatal("no session cookie")
	return nil
}

func setupForm(user, pw, confirm string) url.Values {
	return url.Values{"username": {user}, "password": {pw}, "confirm": {confirm}}
}

func TestFirstRunSetup(t *testing.T) {
	e := newBareEnv(t, false, nil)

	for _, path := range []string{"/", "/login", "/settings"} {
		if rec := do(e.h, "GET", path, nil); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/setup" {
			t.Errorf("GET %s before setup: %d %q", path, rec.Code, rec.Header().Get("Location"))
		}
	}
	if rec := do(e.h, "POST", "/login", url.Values{"username": {"me"}, "password": {testPassword}}); rec.Header().Get("Location") != "/setup" {
		t.Errorf("sign-in before setup: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	page := do(e.h, "GET", "/setup", nil)
	if page.Code != 200 || !strings.Contains(page.Body.String(), `name="confirm"`) || strings.Contains(page.Body.String(), "Encrypt and continue") {
		t.Fatalf("setup page: %d", page.Code)
	}

	for name, form := range map[string]url.Values{
		"mismatch": setupForm("me", testPassword, testPassword+"x"),
		"short":    setupForm("me", "short", "short"),
		"no user":  setupForm("  ", testPassword, testPassword),
	} {
		rec := do(e.h, "POST", "/setup", form)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `class="error"`) {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
	if _, err := os.Stat(e.paths.Vault()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a rejected setup wrote the key file")
	}

	rec := do(e.h, "POST", "/setup", setupForm(" me ", testPassword, testPassword))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Fatalf("setup: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	c := sessionCookie(t, rec)
	if home := do(e.h, "GET", "/", nil, withCookie(c)); home.Code != 200 || !strings.Contains(home.Body.String(), "No memories yet") {
		t.Errorf("home after setup: %d", home.Code)
	}
	for _, f := range []string{e.paths.Vault(), e.paths.DB()} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}

	// Setup is over: the page goes away and can't be replayed to take over the library.
	if rec := do(e.h, "GET", "/setup", nil); rec.Header().Get("Location") != "/login" {
		t.Errorf("setup page after setup: %d", rec.Code)
	}
	before, _ := os.ReadFile(e.paths.Vault())
	if rec := do(e.h, "POST", "/setup", setupForm("intruder", "intruder password", "intruder password")); rec.Header().Get("Location") != "/login" {
		t.Errorf("second setup: %d", rec.Code)
	}
	if after, _ := os.ReadFile(e.paths.Vault()); !bytes.Equal(before, after) {
		t.Error("second setup changed the key file")
	}
	// The username was trimmed.
	if rec := do(e.h, "POST", "/login", url.Values{"username": {"me"}, "password": {testPassword}}); rec.Code != http.StatusSeeOther {
		t.Errorf("sign-in after setup: %d", rec.Code)
	}
}

func TestSetupEncryptsExistingLibrary(t *testing.T) {
	paths := config.Paths{Dir: t.TempDir()}
	plain, err := driver.Open("file:" + paths.LegacyDB())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(plain); err != nil {
		t.Fatal(err)
	}
	plain.Exec(`INSERT INTO posts (caption, location, date) VALUES ('Old trip', 'Porto', '2025-05-01T10:00')`)
	plain.Close()

	e := newEnvAt(t, paths, false, nil)
	if page := do(e.h, "GET", "/setup", nil); !strings.Contains(page.Body.String(), "Encrypt and continue") {
		t.Error("setup page doesn't mention the existing library")
	}
	rec := do(e.h, "POST", "/setup", setupForm("me", testPassword, testPassword))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body.String())
	}
	home := do(e.h, "GET", "/?q=porto", nil, withCookie(sessionCookie(t, rec)))
	if !strings.Contains(home.Body.String(), "Old trip") {
		t.Error("existing memory missing after conversion")
	}
	if _, err := os.Stat(paths.LegacyDB()); !errors.Is(err, os.ErrNotExist) {
		t.Error("unencrypted original still there")
	}
}

func TestRestartStaysLockedUntilSignIn(t *testing.T) {
	first := newTestEnv(t, false, nil)
	c := loginCookie(t, first.h)
	first.db.Exec(`INSERT INTO posts (caption, date) VALUES ('kept', '2026-01-01T00:00')`)

	// A restart: same data folder, new process.
	e := newEnvAt(t, first.paths, false, nil)
	if rec := do(e.h, "GET", "/", nil, withCookie(c)); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("locked home: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if page := do(e.h, "GET", "/login", nil, withCookie(c)); page.Code != 200 || !strings.Contains(page.Body.String(), "Sign in to unlock") {
		t.Errorf("locked login page: %d", page.Code)
	}
	if rec := do(e.h, "POST", "/login", url.Values{"username": {"me"}, "password": {"wrong password"}}); rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong password while locked: %d", rec.Code)
	}
	if e.s.unlocked.Load() {
		t.Fatal("a wrong password unlocked the library")
	}
	if rec := do(e.h, "POST", "/login", url.Values{"username": {"me"}, "password": {testPassword}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("unlock: %d", rec.Code)
	}
	// The cookie from before the restart works again: same key, same credentials.
	if home := do(e.h, "GET", "/", nil, withCookie(c)); home.Code != 200 || !strings.Contains(home.Body.String(), "kept") {
		t.Errorf("home after unlock: %d", home.Code)
	}
}

func TestSettingsPageSavesAndValidates(t *testing.T) {
	e := newTestEnv(t, false, func(c *config.Settings) { c.TrustProxy = true })
	c := loginCookie(t, e.h)

	if rec := do(e.h, "GET", "/settings", nil); rec.Header().Get("Location") != "/login" {
		t.Errorf("settings without signing in: %d", rec.Code)
	}
	page := do(e.h, "GET", "/settings", nil, withCookie(c)).Body.String()
	for _, want := range []string{`name="thumb_size" value="200"`, `name="trust_proxy" role="switch" checked`, `value="me"`, "plain HTTP"} {
		if !strings.Contains(page, want) {
			t.Errorf("settings page lacks %q", want)
		}
	}

	form := url.Values{"session_days": {"30"}, "thumb_size": {"640"}, "max_upload_mb": {"50"}, "keep_originals": {"on"}}
	rec := do(e.h, "POST", "/settings", form, withCookie(c))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Saved.") {
		t.Fatalf("save: %d", rec.Code)
	}
	want := config.Settings{SessionDays: 30, ThumbSize: 640, MaxUploadMB: 50, KeepOriginals: true}
	if got := e.s.cfg(); got != want {
		t.Errorf("settings = %+v, want %+v", got, want)
	}
	// Applied at once: the new-memory form now keeps originals.
	if !strings.Contains(do(e.h, "GET", "/new", nil, withCookie(c)).Body.String(), "data-keep-originals") {
		t.Error("keep-originals not applied")
	}

	bad := url.Values{"session_days": {"30"}, "thumb_size": {"9"}, "max_upload_mb": {"x"}}
	rec = do(e.h, "POST", "/settings", bad, withCookie(c))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "whole number for the upload limit") {
		t.Errorf("bad number: %d", rec.Code)
	}
	bad.Set("max_upload_mb", "50")
	rec = do(e.h, "POST", "/settings", bad, withCookie(c), htmx)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Thumbnails can be") || strings.Contains(rec.Body.String(), "<html") {
		t.Errorf("htmx out of range: %d", rec.Code)
	}
	if e.s.cfg() != want {
		t.Error("a rejected change was applied")
	}
}

func TestAccountChange(t *testing.T) {
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)
	other := loginCookie(t, e.h) // another device
	const newPassword = "a whole new password"

	rec := do(e.h, "POST", "/settings/account", url.Values{"username": {"me"}, "current": {"not it"}, "password": {newPassword}, "confirm": {newPassword}}, withCookie(c))
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "current password is wrong") {
		t.Errorf("wrong current: %d", rec.Code)
	}
	rec = do(e.h, "POST", "/settings/account", url.Values{"username": {"me"}, "current": {testPassword}, "password": {newPassword}, "confirm": {"different"}}, withCookie(c))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "don&#39;t match") {
		t.Errorf("mismatch: %d %s", rec.Code, rec.Body.String())
	}

	rec = do(e.h, "POST", "/settings/account", url.Values{"username": {"us"}, "current": {testPassword}, "password": {newPassword}, "confirm": {newPassword}}, withCookie(c))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Other devices will need to sign in again") {
		t.Fatalf("change: %d", rec.Code)
	}
	fresh := sessionCookie(t, rec)
	if do(e.h, "GET", "/", nil, withCookie(fresh)).Code != 200 {
		t.Error("this browser was signed out")
	}
	for name, old := range map[string]*http.Cookie{"same browser's old cookie": c, "other device": other} {
		if do(e.h, "GET", "/", nil, withCookie(old)).Code != http.StatusSeeOther {
			t.Errorf("%s still signed in", name)
		}
	}
	if rec := do(e.h, "POST", "/login", url.Values{"username": {"me"}, "password": {testPassword}}); rec.Code != http.StatusUnauthorized {
		t.Errorf("old credentials: %d", rec.Code)
	}
	if rec := do(e.h, "POST", "/login", url.Values{"username": {"us"}, "password": {newPassword}}); rec.Code != http.StatusSeeOther {
		t.Errorf("new credentials: %d", rec.Code)
	}

	// Blank new password keeps the current one; the new key file survives a restart.
	rec = do(e.h, "POST", "/settings/account", url.Values{"username": {"we"}, "current": {newPassword}}, withCookie(fresh))
	if rec.Code != 200 {
		t.Fatalf("rename only: %d %s", rec.Code, rec.Body.String())
	}
	restarted := newEnvAt(t, e.paths, false, nil)
	if rec := do(restarted.h, "POST", "/login", url.Values{"username": {"we"}, "password": {newPassword}}); rec.Code != http.StatusSeeOther {
		t.Errorf("after restart: %d", rec.Code)
	}
}

func TestAccountChangeCountsTowardLockout(t *testing.T) {
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)
	for i := 0; i < loginFailuresPerClient; i++ {
		do(e.h, "POST", "/settings/account", url.Values{"username": {"me"}, "current": {"guess"}}, withCookie(c))
	}
	rec := do(e.h, "POST", "/settings/account", url.Values{"username": {"me"}, "current": {testPassword}}, withCookie(c))
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("after %d wrong passwords: %d", loginFailuresPerClient, rec.Code)
	}
}
