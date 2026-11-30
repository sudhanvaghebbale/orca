// Package vault keeps Orca's login and the key that encrypts its database, in one small file.
//
// The password is never stored. PBKDF2-HMAC-SHA256 (salted, DefaultIterations rounds) turns it
// into a master secret, from which two keys are derived with HMAC:
//
//   - a verifier, stored, that proves a password is right without revealing it;
//   - a key-encryption key, never stored, that unwraps the database key (AES-256-GCM).
//
// The database key itself is random, so changing the password only re-wraps it; the database is
// not re-encrypted. Without the password the file reveals only the username.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/sudhanva/orca/internal/fsutil"
)

const (
	// DefaultIterations is OWASP's recommendation for PBKDF2-HMAC-SHA256. A sign-in takes a
	// fraction of a second on a laptop and about a second on a Raspberry Pi; a guess costs an
	// attacker the same.
	DefaultIterations = 600_000
	// KeySize is the database key length: two AES-256 keys, for AES-256-XTS.
	KeySize = 64

	MinPasswordLen = 10
	MaxPasswordLen = 1024
	MaxUsernameLen = 100

	version  = 1
	kdfName  = "pbkdf2-hmac-sha256"
	saltSize = 16
	// The stored iteration count is trusted, within reason: these bounds stop a damaged file from
	// making every sign-in hang.
	minIterations = 1_000
	maxIterations = 50_000_000
)

var (
	// ErrWrongCredentials is the only answer to a bad username or password, so the two can't be
	// told apart.
	ErrWrongCredentials = errors.New("wrong username or password")
	ErrExists           = errors.New("the key file already exists")
)

// record is the file's JSON. []byte fields are base64.
type record struct {
	Version    int    `json:"version"`
	Username   string `json:"username"`
	KDF        string `json:"kdf"`
	Iterations int    `json:"iterations"`
	Salt       []byte `json:"salt"`
	Verifier   []byte `json:"verifier"`
	WrappedKey []byte `json:"wrapped_key"`
}

type Vault struct {
	path string
	mu   sync.Mutex
	rec  record
}

// Load reads the vault at path. A missing file is reported as an error wrapping os.ErrNotExist.
func Load(path string) (*Vault, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var rec record
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, fmt.Errorf("%s is damaged: %w", path, err)
	}
	if err := rec.check(); err != nil {
		return nil, fmt.Errorf("%s is damaged: %w", path, err)
	}
	return &Vault{path: path, rec: rec}, nil
}

func (r record) check() error {
	switch {
	case r.Version != version:
		return fmt.Errorf("unsupported version %d", r.Version)
	case r.KDF != kdfName:
		return fmt.Errorf("unsupported key derivation %q", r.KDF)
	case r.Iterations < minIterations || r.Iterations > maxIterations:
		return fmt.Errorf("iteration count %d out of range", r.Iterations)
	case len(r.Salt) != saltSize || len(r.Verifier) != sha256.Size || len(r.WrappedKey) == 0:
		return errors.New("missing fields")
	case r.Username == "":
		return errors.New("no username")
	}
	return nil
}

// Create writes a new vault holding dbKey, protected by username and password. It refuses to
// replace an existing file: losing the old one would lose the database it unlocks.
func Create(path, username, password string, dbKey []byte, iterations int) (*Vault, error) {
	if len(dbKey) != KeySize {
		return nil, fmt.Errorf("database key must be %d bytes", KeySize)
	}
	if err := CheckUsername(username); err != nil {
		return nil, err
	}
	if err := CheckPassword(password); err != nil {
		return nil, err
	}
	if ok, err := fsutil.Exists(path); err != nil {
		return nil, err
	} else if ok {
		return nil, ErrExists
	}
	rec, err := seal(username, password, dbKey, iterations)
	if err != nil {
		return nil, err
	}
	v := &Vault{path: path, rec: rec}
	if err := v.save(); err != nil {
		return nil, err
	}
	return v, nil
}

// Username is the account's name, for prefilling forms.
func (v *Vault) Username() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.rec.Username
}

// Unlock checks the credentials and returns the database key. The password is always run through
// PBKDF2, even for an unknown username, so a wrong username takes as long as a wrong password.
func (v *Vault) Unlock(username, password string) ([]byte, error) {
	v.mu.Lock()
	rec := v.rec
	v.mu.Unlock()
	return rec.open(username, password)
}

// Change verifies currentPassword (first, so a wrong one is always reported as such), then stores the same database key under newUsername and
// newPassword with a fresh salt. It returns the database key so the caller can derive the new
// session key. Every existing session ends, because the session key depends on the verifier.
func (v *Vault) Change(currentPassword, newUsername, newPassword string, iterations int) ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	dbKey, err := v.rec.open(v.rec.Username, currentPassword)
	if err != nil {
		return nil, err
	}
	if err := CheckUsername(newUsername); err != nil {
		return nil, err
	}
	if err := CheckPassword(newPassword); err != nil {
		return nil, err
	}
	rec, err := seal(newUsername, newPassword, dbKey, iterations)
	if err != nil {
		return nil, err
	}
	old := v.rec
	v.rec = rec
	if err := v.save(); err != nil {
		v.rec = old
		return nil, err
	}
	return dbKey, nil
}

// SessionKey derives the key that signs session cookies. It needs the database key, which only
// exists in memory once Orca is unlocked, so a copy of the data folder can't mint sessions. It also
// covers the username and verifier, so changing either ends every session.
func (v *Vault) SessionKey(dbKey []byte) []byte {
	v.mu.Lock()
	defer v.mu.Unlock()
	mac := hmac.New(sha256.New, dbKey)
	mac.Write([]byte("orca/session/v1\x00" + v.rec.Username + "\x00"))
	mac.Write(v.rec.Verifier)
	return mac.Sum(nil)
}

// CheckUsername applies the username rules.
func CheckUsername(u string) error {
	switch {
	case u == "":
		return errors.New("Choose a username.")
	case utf8.RuneCountInString(u) > MaxUsernameLen:
		return fmt.Errorf("Usernames are at most %d characters.", MaxUsernameLen)
	case strings.TrimSpace(u) != u:
		return errors.New("The username can't start or end with a space.")
	}
	return nil
}

// CheckPassword applies the password rules.
func CheckPassword(p string) error {
	switch n := utf8.RuneCountInString(p); {
	case n < MinPasswordLen:
		return fmt.Errorf("The password needs at least %d characters. A few words make a good one.", MinPasswordLen)
	case n > MaxPasswordLen:
		return fmt.Errorf("Passwords are at most %d characters.", MaxPasswordLen)
	}
	return nil
}

func (v *Vault) save() error {
	data, err := json.MarshalIndent(v.rec, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(v.path, append(data, '\n'), 0o600)
}

// derive runs PBKDF2 and splits the result into the stored verifier and the wrapping key.
func derive(password string, salt []byte, iterations int) (verifier, kek []byte, err error) {
	master, err := pbkdf2.Key(sha256.New, password, salt, iterations, sha256.Size)
	if err != nil {
		return nil, nil, err
	}
	return label(master, "orca/verifier/v1"), label(master, "orca/wrap/v1"), nil
}

func label(key []byte, what string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(what))
	return mac.Sum(nil)
}

var wrapAD = []byte("orca/dbkey/v1")

func seal(username, password string, dbKey []byte, iterations int) (record, error) {
	if iterations < minIterations || iterations > maxIterations {
		return record{}, fmt.Errorf("iteration count %d out of range", iterations)
	}
	salt := make([]byte, saltSize)
	rand.Read(salt)
	verifier, kek, err := derive(password, salt, iterations)
	if err != nil {
		return record{}, err
	}
	aead, err := newAEAD(kek)
	if err != nil {
		return record{}, err
	}
	nonce := make([]byte, aead.NonceSize())
	rand.Read(nonce)
	return record{
		Version: version, Username: username, KDF: kdfName, Iterations: iterations,
		Salt: salt, Verifier: verifier, WrappedKey: aead.Seal(nonce, nonce, dbKey, wrapAD),
	}, nil
}

func (r record) open(username, password string) ([]byte, error) {
	verifier, kek, err := derive(password, r.Salt, r.Iterations)
	if err != nil {
		return nil, err
	}
	// Compare both before deciding; hashing the usernames gives equal-length inputs.
	gotUser, wantUser := sha256.Sum256([]byte(username)), sha256.Sum256([]byte(r.Username))
	userOK := subtle.ConstantTimeCompare(gotUser[:], wantUser[:]) == 1
	passOK := hmac.Equal(verifier, r.Verifier)
	if !userOK || !passOK {
		return nil, ErrWrongCredentials
	}
	aead, err := newAEAD(kek)
	if err != nil {
		return nil, err
	}
	n := aead.NonceSize()
	if len(r.WrappedKey) < n {
		return nil, errors.New("the key file is damaged")
	}
	dbKey, err := aead.Open(nil, r.WrappedKey[:n], r.WrappedKey[n:], wrapAD)
	if err != nil || len(dbKey) != KeySize {
		// The password was right but the key doesn't decrypt: the file was altered.
		return nil, errors.New("the key file is damaged: the password is right but the database key doesn't decrypt")
	}
	return dbKey, nil
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
