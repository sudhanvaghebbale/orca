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
)

type Config struct {
	Username      string
	Password      string
	SessionSecret []byte
	SessionTTL    time.Duration
	CookieSecure  bool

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

// Load builds a Config from the environment and validates it.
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
	secret := required("SESSION_SECRET")
	if secret != "" && len(secret) < 32 {
		problems = append(problems, "SESSION_SECRET must be at least 32 characters (try: openssl rand -base64 32)")
	}
	c.SessionSecret = []byte(secret)

	days := intEnv("SESSION_DAYS", 90, &problems)
	c.SessionTTL = time.Duration(days) * 24 * time.Hour
	c.CookieSecure = boolEnv("COOKIE_SECURE", false)
	c.KeepOriginals = boolEnv("KEEP_ORIGINALS", false)
	c.StoreGPSDefault = boolEnv("STORE_GPS_DEFAULT", false)
	c.ThumbSize = intEnv("THUMB_SIZE", 800, &problems)
	c.MaxUploadMB = intEnv("MAX_UPLOAD_MB", 300, &problems)
	c.DBPath = strEnv("DB_PATH", "./data/photos.db")
	c.UploadsDir = strEnv("UPLOADS_DIR", "./data/uploads")
	c.Port = strEnv("PORT", "3000")

	if len(problems) > 0 {
		return nil, fmt.Errorf("invalid configuration: %s (copy .env.example to .env and fill it in)", strings.Join(problems, "; "))
	}
	return c, nil
}

func strEnv(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func boolEnv(name string, def bool) bool {
	v := os.Getenv(name)
	if v == "" {
		return def
	}
	return v == "true"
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
