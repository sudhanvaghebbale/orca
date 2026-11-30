package server

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sudhanva/orca/internal/config"
	"github.com/sudhanva/orca/internal/vault"
)

type settingsData struct {
	base
	S        config.Settings
	Username string
	// HTTPS is whether this visit is over HTTPS, which decides whether the session cookie is Secure.
	HTTPS bool
	// Messages for each of the two forms.
	Saved, Error               string
	AccountSaved, AccountError string
	MinPassword                int
	Limits                     settingsLimits
}

type settingsLimits struct{ MinDays, MaxDays, MinThumb, MaxThumb, MinUpload, MaxUpload int }

var limits = settingsLimits{
	config.MinSessionDays, config.MaxSessionDays,
	config.MinThumbSize, config.MaxThumbSize,
	config.MinUploadMB, config.MaxUploadMB,
}

func (s *Server) settingsData(r *http.Request) settingsData {
	s.mu.Lock()
	username := s.vault.Username()
	s.mu.Unlock()
	return settingsData{
		base: base{Title: "Settings", App: true}, S: s.cfg(), Username: username, HTTPS: s.isHTTPS(r),
		MinPassword: vault.MinPasswordLen, Limits: limits,
	}
}

// showSettings renders the page, or just its body for the dialog. A rejected form still goes out
// as 200 to htmx, which only swaps successful responses.
func (s *Server) showSettings(w http.ResponseWriter, r *http.Request, status int, data settingsData) {
	if r.Header.Get("HX-Request") == "true" {
		status = http.StatusOK
	}
	s.r.show(w, r, status, "settings", data)
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	s.showSettings(w, r, http.StatusOK, s.settingsData(r))
}

func (s *Server) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	data := s.settingsData(r)
	next, err := settingsFromForm(r)
	if err == nil {
		err = s.settings.Set(next)
	}
	if err != nil {
		data.Error = err.Error()
		if next != (config.Settings{}) {
			data.S = next // keep what was typed
		}
		s.showSettings(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	slog.Info("settings changed", "settings", fmt.Sprintf("%+v", next))
	data.S = s.cfg()
	data.HTTPS = s.isHTTPS(r) // the proxy setting may have changed it
	data.Saved = "Saved."
	s.showSettings(w, r, http.StatusOK, data)
}

func settingsFromForm(r *http.Request) (config.Settings, error) {
	var bad []string
	num := func(name, label string) int {
		n, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue(name)))
		if err != nil {
			bad = append(bad, label)
		}
		return n
	}
	on := func(name string) bool { return r.PostFormValue(name) == "on" }
	s := config.Settings{
		SessionDays:   num("session_days", "sign-in length"),
		ThumbSize:     num("thumb_size", "thumbnail size"),
		MaxUploadMB:   num("max_upload_mb", "upload limit"),
		KeepOriginals: on("keep_originals"),
		LANOnly:       on("lan_only"),
		TrustProxy:    on("trust_proxy"),
	}
	if len(bad) > 0 {
		return s, fmt.Errorf("Enter a whole number for the %s.", strings.Join(bad, " and "))
	}
	return s, nil
}

// handleSaveAccount changes the username and/or password. It needs the current password, counts
// wrong ones toward the sign-in lockout, and ends every other session: the session key depends on
// the credentials, so only this browser gets a new cookie.
func (s *Server) handleSaveAccount(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	data := s.settingsData(r)
	username := strings.TrimSpace(r.PostFormValue("username"))
	current, password, confirm := r.PostFormValue("current"), r.PostFormValue("password"), r.PostFormValue("confirm")
	fail := func(status int, msg string) {
		data.AccountError = msg
		data.Username = username
		s.showSettings(w, r, status, data)
	}

	if err := vault.CheckUsername(username); err != nil {
		fail(http.StatusUnprocessableEntity, err.Error())
		return
	}
	if password == "" { // keep the current password
		password = current
	} else {
		if password != confirm {
			fail(http.StatusUnprocessableEntity, "The two new passwords don't match.")
			return
		}
		if err := vault.CheckPassword(password); err != nil {
			fail(http.StatusUnprocessableEntity, err.Error())
			return
		}
	}

	client := s.clientKey(r)
	if ok, wait := s.limiter.Allow(client); !ok {
		fail(http.StatusTooManyRequests, fmt.Sprintf("Too many wrong passwords. Try again in %d minutes.", int(wait/time.Minute)+1))
		return
	}

	s.checks <- struct{}{}
	defer func() { <-s.checks }()
	s.mu.Lock()
	defer s.mu.Unlock()
	dbKey, err := s.vault.Change(current, username, password, s.iterations)
	switch {
	case errors.Is(err, vault.ErrWrongCredentials):
		s.limiter.Fail(client)
		slog.Warn("account change with a wrong password", "client", client)
		time.Sleep(s.loginFailDelay)
		fail(http.StatusUnauthorized, "The current password is wrong.")
		return
	case err != nil:
		slog.Error("account change failed", "err", err)
		fail(http.StatusUnprocessableEntity, err.Error())
		return
	}
	s.limiter.Succeed(client)
	s.auth.SetKey(s.vault.SessionKey(dbKey))
	s.auth.Issue(w, r)
	slog.Info("account changed; other sessions ended")
	data.Username = username
	data.AccountSaved = "Saved. Other devices will need to sign in again."
	s.showSettings(w, r, http.StatusOK, data)
}
