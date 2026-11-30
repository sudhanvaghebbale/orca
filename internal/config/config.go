// Package config holds where Orca keeps its files and the settings changed on the Settings page.
//
// There are no environment variables or .env files. The only things given on the command line are
// the data folder and the listen address; everything else lives in <data>/settings.json, written by
// the app. None of it is secret: the login lives in the vault and the memories in the encrypted
// database.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/sudhanva/orca/internal/fsutil"
)

// Paths names everything Orca keeps in its data folder.
type Paths struct{ Dir string }

func (p Paths) DB() string       { return filepath.Join(p.Dir, "orca.db") }
func (p Paths) Vault() string    { return filepath.Join(p.Dir, "orca.key") }
func (p Paths) Settings() string { return filepath.Join(p.Dir, "settings.json") }
func (p Paths) Uploads() string  { return filepath.Join(p.Dir, "uploads") }

// LegacyDB is where versions before encryption kept their (unencrypted) database. Setup encrypts
// it into DB() and deletes it.
func (p Paths) LegacyDB() string { return filepath.Join(p.Dir, "photos.db") }

// Settings are the preferences on the Settings page.
type Settings struct {
	// SessionDays is how long a sign-in lasts.
	SessionDays int `json:"session_days"`
	// KeepOriginals uploads and keeps each photo's untouched original; otherwise the browser
	// shrinks photos before uploading.
	KeepOriginals bool `json:"keep_originals"`
	// ThumbSize is the long edge of thumbnails, in pixels.
	ThumbSize int `json:"thumb_size"`
	// MaxUploadMB caps one upload request.
	MaxUploadMB int `json:"max_upload_mb"`
	// LANOnly refuses any request whose connecting address isn't on a private network (home Wi-Fi,
	// loopback, Docker), so Orca stays unreachable from the internet even if a port is forwarded.
	LANOnly bool `json:"lan_only"`
	// TrustProxy makes Orca believe the X-Forwarded-For and X-Forwarded-Proto headers that a
	// reverse proxy in front of it adds: for the sign-in rate limit, and to know the visitor is on
	// HTTPS (which makes the session cookie Secure).
	TrustProxy bool `json:"trust_proxy"`
}

// Limits for the numeric settings, shown on the Settings page too.
const (
	MinSessionDays, MaxSessionDays = 1, 365
	MinThumbSize, MaxThumbSize     = 200, 2000
	MinUploadMB, MaxUploadMB       = 1, 10_000
)

// Defaults are the settings of a new install.
func Defaults() Settings {
	return Settings{SessionDays: 90, ThumbSize: 800, MaxUploadMB: 300, LANOnly: true}
}

// Validate reports the first setting out of range, as a message for the Settings page.
func (s Settings) Validate() error {
	switch {
	case s.SessionDays < MinSessionDays || s.SessionDays > MaxSessionDays:
		return fmt.Errorf("Sign-ins can last %d to %d days.", MinSessionDays, MaxSessionDays)
	case s.ThumbSize < MinThumbSize || s.ThumbSize > MaxThumbSize:
		return fmt.Errorf("Thumbnails can be %d to %d pixels.", MinThumbSize, MaxThumbSize)
	case s.MaxUploadMB < MinUploadMB || s.MaxUploadMB > MaxUploadMB:
		return fmt.Errorf("The upload limit can be %d to %d MB.", MinUploadMB, MaxUploadMB)
	}
	return nil
}

// Store holds the current settings and saves changes to disk. It is safe for concurrent use;
// changes take effect on the next request.
type Store struct {
	path string
	mu   sync.RWMutex
	cur  Settings
}

// Open reads the settings file, or starts from Defaults if there is none yet. Settings missing
// from the file (added in a later version) keep their defaults.
func Open(path string) (*Store, error) {
	s := Defaults()
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(data, &s); err != nil {
			return nil, fmt.Errorf("%s is damaged: %w", path, err)
		}
		if err := s.Validate(); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	return &Store{path: path, cur: s}, nil
}

// Memory returns a Store that never touches the disk, for tests.
func Memory(s Settings) *Store { return &Store{cur: s} }

// Get returns a copy of the current settings.
func (st *Store) Get() Settings {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return st.cur
}

// Set validates s, writes it to disk and makes it current.
func (st *Store) Set(s Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.path != "" {
		data, err := json.MarshalIndent(s, "", "  ")
		if err != nil {
			return err
		}
		if err := fsutil.WriteFileAtomic(st.path, append(data, '\n'), 0o600); err != nil {
			return err
		}
	}
	st.cur = s
	return nil
}
