// Package config reads Orca's settings from the environment (optionally seeded from a .env file).
package config

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	placeholderPassword = "change-me" // the value in .env.example
	minPasswordLen      = 10
)

type Config struct {
	Username      string
	Password      string
	SessionSecret []byte
	SessionTTL    time.Duration
	CookieSecure  bool
	// TrustProxy makes the sign-in rate limit identify clients by the X-Forwarded-For header that a
	// reverse proxy in front of Orca adds, instead of by the proxy's own address.
	TrustProxy bool
	// LANOnly refuses any request whose connecting address isn't on a private network (home Wi-Fi,
	// loopback, Docker), so Orca stays unreachable from the internet even if a port is forwarded.
	LANOnly bool

	KeepOriginals   bool
	StoreGPSDefault bool
	ThumbSize       int
	MaxUploadMB     int

	DBPath     string
	UploadsDir string
	Port       string
}

// LoadDotEnv sets variables from a .env file without overriding ones already in the environment.
// A missing file is not an error.
func LoadDotEnv(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		if _, set := os.LookupEnv(key); !set {
			if err := os.Setenv(key, value); err != nil {
				return err
			}
		}
	}
	return sc.Err()
}

// Load builds a Config for the server from the environment and validates it.
func Load() (*Config, error) {
	var problems []string
	required := func(name string) string {
		v := os.Getenv(name)
		if v == "" {
			problems = append(problems, "missing "+name)
		}
		return v
	}

	c := &Config{
		Username: required("APP_USERNAME"),
		Password: required("APP_PASSWORD"),
	}
	switch {
	case c.Password == "":
		// already reported as missing
	case c.Password == placeholderPassword:
		problems = append(problems, "APP_PASSWORD is still the example value; choose your own")
	case utf8.RuneCountInString(c.Password) < minPasswordLen:
		problems = append(problems, fmt.Sprintf("APP_PASSWORD must be at least %d characters", minPasswordLen))
	}
	secret := required("SESSION_SECRET")
	if secret != "" && len(secret) < 32 {
		problems = append(problems, "SESSION_SECRET must be at least 32 characters (try: openssl rand -base64 32)")
	}
	c.SessionSecret = []byte(secret)

	days := intEnv("SESSION_DAYS", 90, &problems)
	c.SessionTTL = time.Duration(days) * 24 * time.Hour
	c.CookieSecure = boolEnv("COOKIE_SECURE", false, &problems)
	c.TrustProxy = boolEnv("TRUST_PROXY", false, &problems)
	c.LANOnly = boolEnv("LAN_ONLY", true, &problems)
	c.MaxUploadMB = intEnv("MAX_UPLOAD_MB", 300, &problems)
	c.Port = strEnv("PORT", "3000")
	c.loadStorage(&problems)

	return c, problemsErr(problems)
}

// LoadStorage reads only the photo and storage settings, for command-line tools that open the
// database and uploads directory but have no use for login credentials.
func LoadStorage() (*Config, error) {
	var problems []string
	c := &Config{}
	c.loadStorage(&problems)
	return c, problemsErr(problems)
}

func (c *Config) loadStorage(problems *[]string) {
	c.KeepOriginals = boolEnv("KEEP_ORIGINALS", false, problems)
	c.StoreGPSDefault = boolEnv("STORE_GPS_DEFAULT", false, problems)
	c.ThumbSize = intEnv("THUMB_SIZE", 800, problems)
	c.DBPath = strEnv("DB_PATH", "./data/photos.db")
	c.UploadsDir = strEnv("UPLOADS_DIR", "./data/uploads")
}

func problemsErr(problems []string) error {
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("invalid configuration: %s (copy .env.example to .env and fill it in)", strings.Join(problems, "; "))
}

func strEnv(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

// boolEnv accepts true/false, 1/0, yes/no and on/off in any case. Anything else is an error rather
// than a silent "false": a mistyped COOKIE_SECURE must not quietly turn the protection off.
func boolEnv(name string, def bool, problems *[]string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	switch v {
	case "":
		return def
	case "true", "1", "yes", "on":
		return true
	case "false", "0", "no", "off":
		return false
	}
	*problems = append(*problems, name+" must be true or false")
	return def
}

func intEnv(name string, def int, problems *[]string) int {
	v := os.Getenv(name)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		*problems = append(*problems, name+" must be a positive integer")
		return def
	}
	return n
}
