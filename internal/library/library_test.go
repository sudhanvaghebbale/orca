package library

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ncruces/go-sqlite3/driver"

	"github.com/sudhanva/orca/internal/config"
	"github.com/sudhanva/orca/internal/db"
	"github.com/sudhanva/orca/internal/vault"
)

const (
	testIter = 1000
	pw       = "correct horse battery"
)

func TestSetupNewLibraryThenUnlock(t *testing.T) {
	p := config.Paths{Dir: t.TempDir()}
	lib, err := Setup(p, "me", pw, testIter)
	if err != nil {
		t.Fatal(err)
	}
	if lib.Converted {
		t.Error("nothing to convert, yet Converted")
	}
	lib.DB.Exec(`INSERT INTO posts (caption, date) VALUES ('hello', '2026-01-01T00:00')`)
	lib.DB.Close()

	if _, err := Setup(p, "me", pw, testIter); !errors.Is(err, vault.ErrExists) {
		t.Errorf("second setup = %v", err)
	}

	v, err := vault.Load(p.Vault())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Unlock(p, v, "me", "wrong password"); !errors.Is(err, vault.ErrWrongCredentials) {
		t.Errorf("wrong password = %v", err)
	}
	again, err := Unlock(p, v, "me", pw)
	if err != nil {
		t.Fatal(err)
	}
	defer again.DB.Close()
	var caption string
	if err := again.DB.QueryRow(`SELECT caption FROM posts`).Scan(&caption); err != nil || caption != "hello" {
		t.Errorf("caption = %q, %v", caption, err)
	}
	if !bytes.Equal(again.Key, lib.Key) {
		t.Error("unlock returned a different key")
	}
}

func makeLegacy(t *testing.T, p config.Paths) {
	t.Helper()
	d, err := driver.Open("file:" + p.LegacyDB() + "?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(d); err != nil {
		t.Fatal(err)
	}
	d.Exec(`INSERT INTO posts (id, caption, location, date) VALUES (1, 'Old memory', 'Porto', '2025-01-01T00:00')`)
	d.Close()
}

func TestSetupConvertsAndDeletesLegacyLibrary(t *testing.T) {
	p := config.Paths{Dir: t.TempDir()}
	makeLegacy(t, p)
	if ok, _ := HasLegacy(p); !ok {
		t.Fatal("legacy library not detected")
	}

	lib, err := Setup(p, "me", pw, testIter)
	if err != nil {
		t.Fatal(err)
	}
	defer lib.DB.Close()
	if !lib.Converted {
		t.Error("Converted = false")
	}
	var id int
	if err := lib.DB.QueryRow(`SELECT rowid FROM posts_fts WHERE posts_fts MATCH 'porto'`).Scan(&id); err != nil || id != 1 {
		t.Errorf("converted memory not searchable: %d, %v", id, err)
	}
	for _, f := range []string{p.LegacyDB(), p.LegacyDB() + "-wal", p.LegacyDB() + "-shm"} {
		if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still exists", filepath.Base(f))
		}
	}
	if data, _ := os.ReadFile(p.DB()); bytes.Contains(data, []byte("Old memory")) {
		t.Error("new database holds readable data")
	}
}

// A conversion that crashed before the vault was written leaves the original and a half-made copy;
// running setup again starts over from the original.
func TestSetupRecoversFromInterruptedConversion(t *testing.T) {
	p := config.Paths{Dir: t.TempDir()}
	makeLegacy(t, p)
	os.WriteFile(p.DB(), []byte("half-written garbage"), 0o600)

	lib, err := Setup(p, "me", pw, testIter)
	if err != nil {
		t.Fatal(err)
	}
	defer lib.DB.Close()
	var n int
	if err := lib.DB.QueryRow(`SELECT COUNT(*) FROM posts`).Scan(&n); err != nil || n != 1 {
		t.Errorf("posts = %d, %v", n, err)
	}
}

func TestSetupWontReplaceDatabaseWithoutKeyFile(t *testing.T) {
	p := config.Paths{Dir: t.TempDir()}
	os.WriteFile(p.DB(), []byte("someone's encrypted library"), 0o600)
	if _, err := Setup(p, "me", pw, testIter); err == nil || !strings.Contains(err.Error(), "key file") {
		t.Fatalf("setup = %v", err)
	}
	if data, _ := os.ReadFile(p.DB()); string(data) != "someone's encrypted library" {
		t.Error("existing database was touched")
	}
}

func TestSetupRejectsWeakPasswordBeforeTouchingAnything(t *testing.T) {
	p := config.Paths{Dir: t.TempDir()}
	makeLegacy(t, p)
	if _, err := Setup(p, "me", "short", testIter); err == nil {
		t.Fatal("weak password accepted")
	}
	if _, err := os.Stat(p.DB()); !errors.Is(err, os.ErrNotExist) {
		t.Error("database created despite the rejected password")
	}
	if ok, _ := HasLegacy(p); !ok {
		t.Error("original deleted despite the rejected password")
	}
}

func TestUnlockRefusesMissingDatabase(t *testing.T) {
	p := config.Paths{Dir: t.TempDir()}
	lib, _ := Setup(p, "me", pw, testIter)
	lib.DB.Close()
	db.Remove(p.DB())
	if _, err := Unlock(p, lib.Vault, "me", pw); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Errorf("unlock = %v", err)
	}
}
