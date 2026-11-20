package db

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestOpenAppliesMigrationsIdempotently(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "photos.db")
	d, err := Open(path)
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
	d, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "photos.db")+"?_pragma=foreign_keys(1)")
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
	d, err := Open(filepath.Join(t.TempDir(), "photos.db"))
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
	d, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "photos.db")+"?_pragma=foreign_keys(1)")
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
