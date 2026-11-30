package db

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ncruces/go-sqlite3/driver"
)

var testKey = bytes.Repeat([]byte{0x42}, KeySize)

func TestOpenAppliesMigrationsIdempotently(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "photos.db")
	d, err := Open(path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	var mode string
	if err := d.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode = %q, %v", mode, err)
	}

	for _, table := range []string{"posts", "photos", "tags", "post_tags"} {
		var n int
		if err := d.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n); err != nil || n != 1 {
			t.Errorf("table %s missing (n=%d, err=%v)", table, n, err)
		}
	}

	// Running again must be a no-op, not a "table already exists" failure.
	if err := Migrate(d); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
	files, _ := migrationFiles.ReadDir("migrations")
	var applied int
	if err := d.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&applied); err != nil || applied != len(files) {
		t.Fatalf("applied = %d, want %d (%v)", applied, len(files), err)
	}
}

// Posts created before the search migration must be searchable once it runs.
func TestSearchMigrationBackfillsExistingPosts(t *testing.T) {
	d, err := open(filepath.Join(t.TempDir(), "photos.db"), testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	// Bring the schema to its first version by hand and add data, as an older install would have.
	first, _ := migrationFiles.ReadFile("migrations/0001_init.sql")
	if _, err := d.Exec(string(first)); err != nil {
		t.Fatal(err)
	}
	d.Exec(`CREATE TABLE schema_migrations (version TEXT PRIMARY KEY, applied_at TEXT NOT NULL DEFAULT '')`)
	d.Exec(`INSERT INTO schema_migrations (version) VALUES ('0001_init')`)
	d.Exec(`INSERT INTO posts (id, caption, location, date) VALUES (1, 'Sunset', 'Lisbon', '2026-01-01T00:00')`)
	d.Exec(`INSERT INTO tags (id, name) VALUES (1, 'golden-hour')`)
	d.Exec(`INSERT INTO post_tags (post_id, tag_id) VALUES (1, 1)`)

	if err := Migrate(d); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"sunset", "lisbon", "golden"} {
		var id int
		if err := d.QueryRow(`SELECT rowid FROM posts_fts WHERE posts_fts MATCH ?`, q).Scan(&id); err != nil || id != 1 {
			t.Errorf("%q not found after backfill: id=%d err=%v", q, id, err)
		}
	}
}

func TestForeignKeysCascadeOnEveryConnection(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "photos.db"), testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	res, err := d.Exec(`INSERT INTO posts (date) VALUES ('2026-11-17T14:03')`)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	if _, err := d.Exec(`INSERT INTO photos (post_id, position, file, width, height) VALUES (?, 0, 'a.jpg', 1, 1)`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`DELETE FROM posts WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.QueryRow(`SELECT COUNT(*) FROM photos`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("photos left after cascade: %d, %v", n, err)
	}

	// An orphan insert must be rejected, proving foreign_keys is on.
	if _, err := d.Exec(`INSERT INTO photos (post_id, position, file, width, height) VALUES (999, 0, 'b.jpg', 1, 1)`); err == nil {
		t.Fatal("expected foreign key violation")
	}
}

// A library created before favourites existed gains the flag, off for every memory.
func TestFavoritesMigrationKeepsExistingPosts(t *testing.T) {
	d, err := open(filepath.Join(t.TempDir(), "photos.db"), testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	for _, name := range []string{"0001_init", "0002_search"} {
		body, _ := migrationFiles.ReadFile("migrations/" + name + ".sql")
		if _, err := d.Exec(string(body)); err != nil {
			t.Fatal(err)
		}
	}
	d.Exec(`CREATE TABLE schema_migrations (version TEXT PRIMARY KEY, applied_at TEXT NOT NULL DEFAULT '')`)
	d.Exec(`INSERT INTO schema_migrations (version) VALUES ('0001_init'), ('0002_search')`)
	d.Exec(`INSERT INTO posts (id, caption, date) VALUES (1, 'old memory', '2025-01-01T00:00')`)

	if err := Migrate(d); err != nil {
		t.Fatal(err)
	}
	var fav int
	if err := d.QueryRow(`SELECT favorite FROM posts WHERE id = 1`).Scan(&fav); err != nil || fav != 0 {
		t.Errorf("favorite = %d, %v", fav, err)
	}
	// Search still finds it: the new column must not disturb the full-text index.
	var id int
	if err := d.QueryRow(`SELECT rowid FROM posts_fts WHERE posts_fts MATCH 'old'`).Scan(&id); err != nil || id != 1 {
		t.Errorf("search after migration: %d, %v", id, err)
	}
}

func TestFileIsEncrypted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orca.db")
	d, err := Open(path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO posts (caption, location, date) VALUES ('secret caption', 'Lisbon', '2026-01-01T00:00')`); err != nil {
		t.Fatal(err)
	}
	// While open, the journal files exist; they must be owner-only too.
	for _, f := range []string{path, path + "-wal", path + "-shm"} {
		if info, err := os.Stat(f); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v, %v; want 0600", filepath.Base(f), info.Mode().Perm(), err)
		}
	}
	if _, err := d.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	d.Close()

	for _, f := range []string{path, path + "-wal"} {
		data, err := os.ReadFile(f)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if bytes.HasPrefix(data, []byte("SQLite format 3")) || bytes.Contains(data, []byte("secret caption")) || bytes.Contains(data, []byte("Lisbon")) {
			t.Errorf("%s holds readable data", filepath.Base(f))
		}
	}

	wrong := bytes.Repeat([]byte{0x43}, KeySize)
	if _, err := Open(path, wrong); !errors.Is(err, ErrCantDecrypt) {
		t.Errorf("wrong key: %v", err)
	}
	if _, err := Open(path, testKey[:32]); err == nil {
		t.Error("short key accepted")
	}

	d, err = Open(path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var caption string
	if err := d.QueryRow(`SELECT caption FROM posts`).Scan(&caption); err != nil || caption != "secret caption" {
		t.Errorf("reopen: %q, %v", caption, err)
	}
}

// An unencrypted library from before encryption comes across whole, search index included.
func TestEncryptConvertsPlaintextLibrary(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "photos.db")
	p, err := driver.Open("file:" + plain + "?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(p); err != nil {
		t.Fatal(err)
	}
	p.Exec(`INSERT INTO posts (id, caption, location, date) VALUES (1, 'Sunset', 'Lisbon', '2026-01-01T00:00')`)
	p.Close()

	enc := filepath.Join(dir, "orca.db")
	if err := Encrypt(plain, enc, testKey); err != nil {
		t.Fatal(err)
	}
	if err := Encrypt(plain, enc, testKey); err == nil {
		t.Error("Encrypt overwrote an existing file")
	}
	d, err := Open(enc, testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := Check(d); err != nil {
		t.Fatal(err)
	}
	var id int
	if err := d.QueryRow(`SELECT rowid FROM posts_fts WHERE posts_fts MATCH 'lisbon'`).Scan(&id); err != nil || id != 1 {
		t.Errorf("search after conversion: %d, %v", id, err)
	}
	if data, _ := os.ReadFile(enc); bytes.Contains(data, []byte("Sunset")) {
		t.Error("converted file holds readable data")
	}

	if err := Encrypt(filepath.Join(dir, "missing.db"), filepath.Join(dir, "x.db"), testKey); err == nil {
		t.Error("missing source accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "missing.db")); !errors.Is(err, os.ErrNotExist) {
		t.Error("Encrypt created the missing source")
	}
}

func TestRemoveDeletesJournals(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.db")
	for _, s := range []string{"", "-wal", "-shm"} {
		os.WriteFile(path+s, []byte("x"), 0o600)
	}
	if err := Remove(path); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("left behind: %v", entries)
	}
	if err := Remove(path); err != nil {
		t.Errorf("second Remove: %v", err)
	}
}
