package server

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/sudhanva/orca/internal/posts"
)

// handleFavourite sets or clears a memory's heart. With htmx it answers with the new heart button,
// which replaces the old one in place; without JavaScript it sends the browser back where it was.
func (s *Server) handleFavourite(w http.ResponseWriter, r *http.Request) {
	id, ok := s.postID(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	on := r.PostFormValue("on")
	if on != "0" && on != "1" {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	if err := posts.SetFavorite(r.Context(), s.db, id, on == "1"); err != nil {
		s.postError(w, r, err)
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		s.r.fragment(w, http.StatusOK, "feed", "heart", posts.Post{ID: id, Favorite: on == "1"})
		return
	}
	http.Redirect(w, r, backTo(r, "/"), http.StatusSeeOther)
}

// home is the main page as the visitor last saw it, with the view and search kept. It is where a
// save or a delete sends them back to.
func home(r *http.Request) string {
	if u := backTo(r, "/"); u == "/" || strings.HasPrefix(u, "/?") {
		return u
	}
	return "/"
}

// backTo returns the page the request came from if it is on this site, otherwise fallback. Only the
// path and query are used, so a forged Referer can't send anyone to another site.
func backTo(r *http.Request, fallback string) string {
	u, err := url.Parse(r.Referer())
	if err != nil || u.Host != r.Host || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return fallback
	}
	return u.RequestURI()
}
