package server

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/sudhanva/orca/internal/auth"
	"github.com/sudhanva/orca/internal/library"
	"github.com/sudhanva/orca/internal/vault"
)

type setupData struct {
	base
	Error    string
	Username string
	// Legacy is true when an unencrypted library from an earlier version will be converted.
	Legacy      bool
	MinPassword int
}

func (s *Server) setupData(errMsg, username string) setupData {
	legacy, err := library.HasLegacy(s.paths)
	if err != nil {
		slog.Warn("couldn't look for an existing library", "err", err)
	}
	return setupData{base: base{Title: "Set up"}, Error: errMsg, Username: username, Legacy: legacy, MinPassword: vault.MinPasswordLen}
}

// handleSetupPage shows the first-run form, only while there is no library.
func (s *Server) handleSetupPage(w http.ResponseWriter, r *http.Request) {
	if s.hasLibrary() {
		auth.Redirect(w, r, "/login")
		return
	}
	s.r.page(w, http.StatusOK, "setup", s.setupData("", ""))
}

// handleSetup creates the library (converting an existing unencrypted one), unlocks it and signs
// the visitor in. Like every page, it is only reachable from the home network while LAN-only is on.
func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	username := strings.TrimSpace(r.PostFormValue("username"))
	password, confirm := r.PostFormValue("password"), r.PostFormValue("confirm")
	fail := func(msg string) { s.r.page(w, http.StatusUnprocessableEntity, "setup", s.setupData(msg, username)) }

	if err := vault.CheckUsername(username); err != nil {
		fail(err.Error())
		return
	}
	if err := vault.CheckPassword(password); err != nil {
		fail(err.Error())
		return
	}
	if password != confirm {
		fail("The two passwords don't match.")
		return
	}

	s.checks <- struct{}{}
	defer func() { <-s.checks }()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.vault != nil { // someone else finished setup first
		auth.Redirect(w, r, "/login")
		return
	}
	lib, err := library.Setup(s.paths, username, password, s.iterations)
	if err != nil {
		slog.Error("setup failed", "err", err)
		fail("Orca couldn't set up the library: " + err.Error())
		return
	}
	s.adopt(lib)
	slog.Info("library created", "converted", lib.Converted)
	s.auth.Issue(w, r)
	auth.Redirect(w, r, "/")
}
