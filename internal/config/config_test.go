package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setEnv(t *testing.T, kv map[string]string) {
	t.Helper()
	for _, k := range []string{"APP_USERNAME", "APP_PASSWORD", "SESSION_SECRET", "SESSION_DAYS", "THUMB_SIZE", "COOKIE_SECURE", "TRUST_PROXY", "KEEP_ORIGINALS", "PORT"} {
		t.Setenv(k, "")
	}
	for k, v := range kv {
		t.Setenv(k, v)
	}
}

func TestLoadValid(t *testing.T) {
	setEnv(t, map[string]string{
		"APP_USERNAME":   "me",
		"APP_PASSWORD":   "a-long-password",
		"SESSION_SECRET": strings.Repeat("x", 32),
		"SESSION_DAYS":   "2",
	})
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.SessionTTL != 48*time.Hour {
		t.Errorf("ttl = %v", c.SessionTTL)
	}
	if c.Port != "3000" || c.ThumbSize != 800 || c.CookieSecure {
		t.Errorf("unexpected defaults: %+v", c)
	}
}

func TestLoadRejectsMissingAndShort(t *testing.T) {
	setEnv(t, nil)
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "missing APP_USERNAME") {
		t.Fatalf("want missing-var error, got %v", err)
	}

	setEnv(t, map[string]string{"APP_USERNAME": "me", "APP_PASSWORD": "a-long-password", "SESSION_SECRET": "short"})
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "at least 32") {
		t.Fatalf("want short-secret error, got %v", err)
	}

	setEnv(t, map[string]string{"APP_USERNAME": "me", "APP_PASSWORD": "a-long-password", "SESSION_SECRET": strings.Repeat("x", 32), "SESSION_DAYS": "abc"})
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "SESSION_DAYS") {
		t.Fatalf("want bad-int error, got %v", err)
	}
}

func TestLoadDotEnvDoesNotOverride(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".env")
	body := "# comment\nFOO_ORCA=from-file\nBAR_ORCA=\"quoted value\"\nBAZ_ORCA=file\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BAZ_ORCA", "from-env")
	os.Unsetenv("FOO_ORCA")
	os.Unsetenv("BAR_ORCA")
	t.Cleanup(func() { os.Unsetenv("FOO_ORCA"); os.Unsetenv("BAR_ORCA") })

	if err := LoadDotEnv(p); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("FOO_ORCA") != "from-file" || os.Getenv("BAR_ORCA") != "quoted value" || os.Getenv("BAZ_ORCA") != "from-env" {
		t.Errorf("got FOO=%q BAR=%q BAZ=%q", os.Getenv("FOO_ORCA"), os.Getenv("BAR_ORCA"), os.Getenv("BAZ_ORCA"))
	}
	if err := LoadDotEnv(filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Errorf("missing file should be fine: %v", err)
	}
}

func TestLoadStorageNeedsNoCredentials(t *testing.T) {
	setEnv(t, nil) // no login settings at all
	t.Setenv("UPLOADS_DIR", "/tmp/somewhere")
	c, err := LoadStorage()
	if err != nil {
		t.Fatalf("LoadStorage: %v", err)
	}
	if c.UploadsDir != "/tmp/somewhere" || c.ThumbSize != 800 || c.DBPath != "./data/photos.db" {
		t.Errorf("unexpected: %+v", c)
	}

	t.Setenv("THUMB_SIZE", "huge")
	if _, err := LoadStorage(); err == nil || !strings.Contains(err.Error(), "THUMB_SIZE") {
		t.Errorf("bad value accepted: %v", err)
	}
}

func TestLoadRejectsWeakPasswords(t *testing.T) {
	for pw, want := range map[string]string{
		"change-me": "example value",
		"short":     "at least 10",
	} {
		setEnv(t, map[string]string{"APP_USERNAME": "me", "APP_PASSWORD": pw, "SESSION_SECRET": strings.Repeat("x", 32)})
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("password %q: want error containing %q, got %v", pw, want, err)
		}
	}
}

func TestBooleansAreStrict(t *testing.T) {
	base := map[string]string{"APP_USERNAME": "me", "APP_PASSWORD": "a-long-password", "SESSION_SECRET": strings.Repeat("x", 32)}
	for v, want := range map[string]bool{"true": true, "TRUE": true, "True": true, "1": true, "yes": true, "false": false, "0": false} {
		env := map[string]string{"COOKIE_SECURE": v}
		for k, x := range base {
			env[k] = x
		}
		setEnv(t, env)
		c, err := Load()
		if err != nil || c.CookieSecure != want {
			t.Errorf("COOKIE_SECURE=%q: got %v, %v; want %v", v, c, err, want)
		}
	}
	// A typo must fail loudly, never silently disable the Secure flag.
	env := map[string]string{"COOKIE_SECURE": "ture"}
	for k, x := range base {
		env[k] = x
	}
	setEnv(t, env)
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "COOKIE_SECURE must be true or false") {
		t.Errorf("want strict-bool error, got %v", err)
	}
}
