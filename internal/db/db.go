// Package db opens Orca's encrypted SQLite database and applies embedded migrations.
//
// The whole file, along with its WAL and any temporary files, is encrypted with AES-256-XTS by the
// pure-Go ncruces driver's "xts" VFS, so Orca still builds without cgo. The key comes from the
// vault; this package never stores it.
package db

import (
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
	"github.com/ncruces/go-sqlite3/ext/fts5"
	_ "github.com/ncruces/go-sqlite3/vfs/xts" // registers the encrypting "xts" VFS
)

// KeySize is the key length Open expects: 64 bytes selects AES-256-XTS.
const KeySize = 64

// ErrCantDecrypt means the file isn't an Orca database this key opens.
var ErrCantDecrypt = errors.New("the database can't be decrypted with this key")

//go:embed migrations/*.sql
var migrationFiles embed.FS

func init() {
	// Search uses FTS5, which this driver ships as an extension; load it on every connection.
	sqlite3.AutoExtension(fts5.Register)
}

// Open opens (creating if needed) the encrypted database at path, applies pending migrations and
// returns a ready handle. A wrong key is reported as ErrCantDecrypt.
func Open(path string, key []byte) (*sql.DB, error) {
	d, err := open(path, key)
	if err != nil {
		return nil, err
	}
	if err := Migrate(d); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// open connects without migrating. The PRAGMAs run on every pooled connection, after the key is
// in place (the key goes in the URI, because the file can't be read before it is known). WAL is
// safe because the file lives on a local disk (never a macOS bind mount into Docker).
func open(path string, key []byte) (*sql.DB, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("db: key must be %d bytes", KeySize)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := ownerOnly(path); err != nil {
		return nil, err
	}
	name, err := encryptedURI(path, key)
	if err != nil {
		return nil, err
	}
	d, err := driver.Open(name, func(c *sqlite3.Conn) error {
		return c.Exec(`PRAGMA busy_timeout=5000; PRAGMA journal_mode=WAL; PRAGMA synchronous=NORMAL;
			PRAGMA foreign_keys=ON; PRAGMA temp_store=MEMORY`)
	})
	if err != nil {
		return nil, err
	}
	// SQLite allows one writer at a time; a small pool avoids pointless lock contention.
	d.SetMaxOpenConns(4)
	if err := d.Ping(); err != nil {
		d.Close()
		if errors.Is(err, sqlite3.NOTADB) {
			return nil, ErrCantDecrypt
		}
		return nil, err
	}
	return d, nil
}

// ownerOnly creates path empty if it doesn't exist (SQLite treats that as a new database) and makes
// it and any journal files beside it readable only by their owner, like everything in the data
// folder. It runs before SQLite opens the file; new -wal files then copy its mode (see modeof).
func ownerOnly(path string) error {
	// The main file, and the -shm file (the WAL index, no row data), which the driver creates
	// without regard to modeof; SQLite initialises an empty one.
	for _, f := range []string{path, path + "-shm"} {
		f, err := os.OpenFile(f, os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			return err
		}
		f.Close()
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if err := os.Chmod(path+suffix, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func encryptedURI(path string, key []byte) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	// modeof: journal and WAL files take the main file's (owner-only) mode.
	return fileURI(abs, url.Values{"vfs": {"xts"}, "hexkey": {hex.EncodeToString(key)}, "modeof": {abs}})
}

func fileURI(path string, q url.Values) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	u := url.URL{Scheme: "file", OmitHost: true, Path: filepath.ToSlash(abs), RawQuery: q.Encode()}
	return u.String(), nil
}

// Encrypt copies the unencrypted SQLite database at src into a new encrypted database at dst,
// page by page with SQLite's backup API, so everything (search index included) comes across as is.
// src is left alone; dst must not exist yet.
func Encrypt(src, dst string, key []byte) error {
	if len(key) != KeySize {
		return fmt.Errorf("db: key must be %d bytes", KeySize)
	}
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("%s already exists", dst)
	}
	// mode=rw: never create an empty source by mistake.
	srcURI, err := fileURI(src, url.Values{"mode": {"rw"}})
	if err != nil {
		return err
	}
	dstURI, err := encryptedURI(dst, key)
	if err != nil {
		return err
	}
	c, err := sqlite3.Open(srcURI)
	if err != nil {
		return fmt.Errorf("open %s: %w", src, err)
	}
	defer c.Close()
	if err := ownerOnly(dst); err != nil {
		return err
	}
	if err := c.Exec(`PRAGMA busy_timeout=5000`); err != nil {
		return err
	}
	if err := quickCheck(c); err != nil {
		return fmt.Errorf("%s: %w", src, err)
	}
	if err := c.Backup("main", dstURI); err != nil {
		return fmt.Errorf("encrypt %s: %w", src, err)
	}
	return nil
}

// Check runs SQLite's quick integrity check on an open database.
func Check(d *sql.DB) error {
	var res string
	if err := d.QueryRow(`PRAGMA quick_check`).Scan(&res); err != nil {
		return err
	}
	if res != "ok" {
		return fmt.Errorf("integrity check failed: %s", res)
	}
	return nil
}

func quickCheck(c *sqlite3.Conn) error {
	stmt, _, err := c.Prepare(`PRAGMA quick_check`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	if !stmt.Step() {
		if err := stmt.Err(); err != nil {
			return err
		}
		return errors.New("integrity check returned nothing")
	}
	if res := stmt.ColumnText(0); res != "ok" {
		return fmt.Errorf("integrity check failed: %s", res)
	}
	return nil
}

// Remove deletes a database file and the journal files SQLite keeps beside it. Missing files are
// not an error.
func Remove(path string) error {
	var errs []error
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Migrate applies every migrations/NNNN_name.sql not yet recorded in schema_migrations, in order,
// each in its own transaction. It is safe to call repeatedly.
func Migrate(d *sql.DB) error {
	if _, err := d.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version    TEXT PRIMARY KEY,
		applied_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
	)`); err != nil {
		return err
	}

	entries, err := migrationFiles.ReadDir("migrations")
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)

	for _, name := range names {
		version := strings.TrimSuffix(name, ".sql")
		var done int
		if err := d.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, version).Scan(&done); err != nil {
			return err
		}
		if done > 0 {
			continue
		}
		body, err := migrationFiles.ReadFile("migrations/" + name)
		if err != nil {
			return err
		}
		if err := applyOne(d, version, string(body)); err != nil {
			return fmt.Errorf("migration %s: %w", version, err)
		}
	}
	return nil
}

func applyOne(d *sql.DB, version, body string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(body); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO schema_migrations (version) VALUES (?)`, version); err != nil {
		return err
	}
	return tx.Commit()
}
