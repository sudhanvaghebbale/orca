package db

import (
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
	var applied int
	if err := d.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&applied); err != nil || applied != 1 {
		t.Fatalf("applied = %d, %v", applied, err)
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
