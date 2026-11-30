// Package library creates and unlocks an Orca library: the vault (login and wrapped key) and the
// encrypted database it opens. The server and the importer both go through here.
package library

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"github.com/sudhanva/orca/internal/config"
	"github.com/sudhanva/orca/internal/db"
	"github.com/sudhanva/orca/internal/fsutil"
	"github.com/sudhanva/orca/internal/vault"
)

// Library is an unlocked library.
type Library struct {
	Vault *vault.Vault
	DB    *sql.DB
	// Key is the database key, needed to derive the session key.
	Key []byte
	// Converted is true when Setup encrypted a library from before encryption.
	Converted bool
}

// HasLegacy reports whether the data folder holds an unencrypted database from before encryption
// that Setup will convert.
func HasLegacy(p config.Paths) (bool, error) { return fsutil.Exists(p.LegacyDB()) }

// Setup creates the library on first run. If an unencrypted database from an earlier version is
// in the data folder, it is encrypted into the new database and then deleted.
//
// The order keeps every crash recoverable: the encrypted copy is made and checked first, then the
// vault holding its key is written, and only then is the original deleted. A crash before the vault
// exists leaves the original untouched (the half-made copy is discarded on the next try); a crash
// after leaves a complete encrypted library plus the original, which the server warns about.
func Setup(p config.Paths, username, password string, iterations int) (*Library, error) {
	if err := vault.CheckUsername(username); err != nil {
		return nil, err
	}
	if err := vault.CheckPassword(password); err != nil {
		return nil, err
	}
	if ok, err := fsutil.Exists(p.Vault()); err != nil {
		return nil, err
	} else if ok {
		return nil, vault.ErrExists
	}
	legacy, err := HasLegacy(p)
	if err != nil {
		return nil, err
	}
	if ok, err := fsutil.Exists(p.DB()); err != nil {
		return nil, err
	} else if ok {
		if !legacy {
			// Without its key file this database can never be opened again, but it isn't ours to
			// delete: maybe the key file is only misplaced.
			return nil, fmt.Errorf("%s exists but its key file %s is missing, so it can't be opened. Put the key file back, or move the database away to start a new library", p.DB(), p.Vault())
		}
		// A conversion that didn't finish: the original is still there, so start it again.
		if err := db.Remove(p.DB()); err != nil {
			return nil, err
		}
	}

	key := make([]byte, db.KeySize)
	rand.Read(key)

	if legacy {
		if err := db.Encrypt(p.LegacyDB(), p.DB(), key); err != nil {
			db.Remove(p.DB())
			return nil, fmt.Errorf("couldn't encrypt the existing library: %w", err)
		}
	}
	d, err := db.Open(p.DB(), key)
	if err == nil && legacy {
		err = db.Check(d)
	}
	if err != nil {
		if d != nil {
			d.Close()
		}
		db.Remove(p.DB())
		return nil, err
	}
	v, err := vault.Create(p.Vault(), username, password, key, iterations)
	if err != nil {
		d.Close()
		db.Remove(p.DB())
		return nil, err
	}
	if legacy {
		if err := db.Remove(p.LegacyDB()); err != nil {
			slog.Warn("the library is encrypted, but the unencrypted original couldn't be deleted; delete it yourself", "path", p.LegacyDB(), "err", err)
		}
		slog.Info("encrypted the existing library", "from", p.LegacyDB(), "to", p.DB())
	}
	return &Library{Vault: v, DB: d, Key: key, Converted: legacy}, nil
}

// Unlock checks the credentials against the vault and opens the database. Wrong credentials are
// vault.ErrWrongCredentials.
func Unlock(p config.Paths, v *vault.Vault, username, password string) (*Library, error) {
	key, err := v.Unlock(username, password)
	if err != nil {
		return nil, err
	}
	// Never quietly start an empty library in place of a missing one.
	if ok, err := fsutil.Exists(p.DB()); err != nil {
		return nil, err
	} else if !ok {
		return nil, fmt.Errorf("the database %s is missing", p.DB())
	}
	d, err := db.Open(p.DB(), key)
	if err != nil {
		if errors.Is(err, db.ErrCantDecrypt) {
			return nil, fmt.Errorf("%s doesn't belong to this key file: %w", p.DB(), err)
		}
		return nil, err
	}
	return &Library{Vault: v, DB: d, Key: key}, nil
}
