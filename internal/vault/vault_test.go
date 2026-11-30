package vault

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testIter = 1000

func newKey() []byte {
	k := make([]byte, KeySize)
	rand.Read(k)
	return k
}

func TestCreateUnlockRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orca.key")
	key := newKey()
	v, err := Create(path, "me", "correct horse battery", key, testIter)
	if err != nil {
		t.Fatal(err)
	}
	got, err := v.Unlock("me", "correct horse battery")
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("unlock: %v", err)
	}

	// From disk too.
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := loaded.Unlock("me", "correct horse battery"); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("unlock after load: %v", err)
	}
	if loaded.Username() != "me" {
		t.Errorf("username = %q", loaded.Username())
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode().Perm())
	}
}

func TestWrongCredentialsLookTheSame(t *testing.T) {
	v, _ := Create(filepath.Join(t.TempDir(), "orca.key"), "me", "correct horse battery", newKey(), testIter)
	for _, c := range [][2]string{{"me", "wrong password!"}, {"you", "correct horse battery"}, {"", ""}} {
		if _, err := v.Unlock(c[0], c[1]); !errors.Is(err, ErrWrongCredentials) {
			t.Errorf("Unlock(%q, %q) = %v", c[0], c[1], err)
		}
	}
}

func TestFileHoldsNoSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orca.key")
	key := newKey()
	Create(path, "me", "correct horse battery", key, testIter)
	data, _ := os.ReadFile(path)
	if bytes.Contains(data, []byte("correct horse")) || bytes.Contains(data, key) {
		t.Error("password or raw key stored in the key file")
	}
	var rec record
	json.Unmarshal(data, &rec)
	if rec.KDF != "pbkdf2-hmac-sha256" || rec.Iterations != testIter || len(rec.Salt) != 16 {
		t.Errorf("record = %+v", rec)
	}
}

func TestDefaultIterationsMatchOWASP(t *testing.T) {
	if DefaultIterations < 600_000 {
		t.Errorf("DefaultIterations = %d", DefaultIterations)
	}
}

func TestCreateRefusesToOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orca.key")
	Create(path, "me", "correct horse battery", newKey(), testIter)
	if _, err := Create(path, "me", "another long password", newKey(), testIter); !errors.Is(err, ErrExists) {
		t.Errorf("second Create = %v", err)
	}
}

func TestCreateEnforcesRules(t *testing.T) {
	dir := t.TempDir()
	for name, c := range map[string][2]string{
		"short password": {"me", "short"},
		"empty user":     {"", "correct horse battery"},
		"spaced user":    {" me", "correct horse battery"},
	} {
		if _, err := Create(filepath.Join(dir, name), c[0], c[1], newKey(), testIter); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := Create(filepath.Join(dir, "k"), "me", "correct horse battery", []byte("short"), testIter); err == nil {
		t.Error("short database key accepted")
	}
}

func TestChangeKeepsKeyAndEndsSessions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orca.key")
	key := newKey()
	v, _ := Create(path, "me", "correct horse battery", key, testIter)
	oldSession := v.SessionKey(key)

	if _, err := v.Change("not the password", "me", "a brand new password", testIter); !errors.Is(err, ErrWrongCredentials) {
		t.Fatalf("change with wrong password = %v", err)
	}
	got, err := v.Change("correct horse battery", "us", "a brand new password", testIter)
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("change: %v", err)
	}
	if bytes.Equal(v.SessionKey(key), oldSession) {
		t.Error("session key survived a password change")
	}

	loaded, _ := Load(path)
	if _, err := loaded.Unlock("me", "correct horse battery"); err == nil {
		t.Error("old credentials still work")
	}
	if got, err := loaded.Unlock("us", "a brand new password"); err != nil || !bytes.Equal(got, key) {
		t.Errorf("new credentials: %v", err)
	}
}

func TestSessionKeyNeedsTheDatabaseKey(t *testing.T) {
	key := newKey()
	v, _ := Create(filepath.Join(t.TempDir(), "orca.key"), "me", "correct horse battery", key, testIter)
	if bytes.Equal(v.SessionKey(key), v.SessionKey(newKey())) {
		t.Error("session key doesn't depend on the database key")
	}
}

func TestLoadRejectsDamage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "orca.key")
	Create(path, "me", "correct horse battery", newKey(), testIter)
	data, _ := os.ReadFile(path)

	if _, err := Load(filepath.Join(dir, "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing: %v", err)
	}
	os.WriteFile(path, []byte("{"), 0o600)
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("garbage: %v", err)
	}
	var rec record
	json.Unmarshal(data, &rec)
	rec.Iterations = 1
	bad, _ := json.Marshal(rec)
	os.WriteFile(path, bad, 0o600)
	if _, err := Load(path); err == nil {
		t.Error("absurd iteration count accepted")
	}

	// A tampered wrapped key is caught even with the right password.
	json.Unmarshal(data, &rec)
	rec.WrappedKey[len(rec.WrappedKey)-1] ^= 1
	bad, _ = json.Marshal(rec)
	os.WriteFile(path, bad, 0o600)
	v, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Unlock("me", "correct horse battery"); err == nil || errors.Is(err, ErrWrongCredentials) {
		t.Errorf("tampered key: %v", err)
	}
}
