// Package server wires Orca's routes, middleware and page handlers together.
package server

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/sudhanva/orca/internal/auth"
	"github.com/sudhanva/orca/internal/config"
	"github.com/sudhanva/orca/internal/photos"
)

type Server struct {
	cfg   *config.Config
	db    *sql.DB
	store *photos.Store
	auth  *auth.Manager
	r     *renderer
	// assets must contain templates/ and static/ (the embedded web.FS, or os.DirFS("web") in dev).
	assets fs.FS
	dev    bool

	loginFailDelay time.Duration
}

func init() {
	// Go's table has no entry for .webmanifest, so the manifest would be served as text/plain.
	mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

// base is embedded in every page's template data; layout.html reads all three fields.
type base struct {
	Title string
	// Nav names the active tab ("home", "search", "new", "archive", "account"), or "other" for pages with no
	// tab of their own. An empty Nav means no app chrome at all (the sign-in page).
	Nav string
	// Back, when set, replaces the wordmark in the phone top bar with a back link to this URL.
	Back string
	// Sheet marks a full-screen form: on phones the top bar and tab bar give way to the form's own header.
	Sheet bool
}

type loginData struct {
	base
	Error    string
	Username string
}

func New(cfg *config.Config, db *sql.DB, store *photos.Store, am *auth.Manager, assets fs.FS, dev bool) (*Server, error) {
	version := "dev"
	if !dev {
		v, err := assetVersion(assets)
		if err != nil {
			return nil, err
		}
		version = v
	}
	r, err := newRenderer(assets, dev, version, "login", "feed", "post", "post_form", "error", "search", "account", "archive")
	if err != nil {
		return nil, err
	}
	return &Server{cfg: cfg, db: db, store: store, auth: am, r: r, assets: assets, dev: dev, loginFailDelay: 500 * time.Millisecond}, nil
}

// Handler returns the full middleware stack and routes.
//
// Everything except /login and /static/ sits behind the session guard. That guard is the security
// boundary: photos added later are served through guarded routes, never as public files.
func (s *Server) Handler() (http.Handler, error) {
	static, err := fs.Sub(s.assets, "static")
	if err != nil {
		return nil, err
	}

	protected := http.NewServeMux()
	protected.HandleFunc("GET /{$}", s.handleFeed)
	protected.HandleFunc("GET /tag/{name}", s.handleTag)
	protected.HandleFunc("GET /search", s.handleSearch)
	protected.HandleFunc("GET /archive", s.handleArchive)
	protected.HandleFunc("GET /account", s.handleAccount)
	protected.HandleFunc("GET /new", s.handleNewForm)
	protected.HandleFunc("POST /new", s.handleCreate)
	protected.HandleFunc("GET /p/{id}", s.handlePost)
	protected.HandleFunc("GET /p/{id}/edit", s.handleEditForm)
	protected.HandleFunc("POST /p/{id}", s.handleUpdate)
	protected.HandleFunc("POST /p/{id}/delete", s.handleDelete)
	protected.HandleFunc("POST /p/{id}/favourite", s.handleFavourite)
	protected.HandleFunc("GET /photos/{id}/{kind}", s.handlePhoto)
	protected.HandleFunc("POST /logout", s.handleLogout)
	protected.HandleFunc("/", s.handleNotFound)

	mux := http.NewServeMux()
	mux.Handle("GET /static/", s.staticHandler(static))
	// The service worker must be served from the root to control the whole app.
	mux.HandleFunc("GET /sw.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache") // browsers must always check for a new worker
		http.ServeFileFS(w, r, s.assets, "static/sw.js")
	})
	mux.HandleFunc("GET /login", s.handleLoginPage)
	mux.HandleFunc("POST /login", s.handleLogin)
	mux.Handle("/", s.auth.Require(protected))

	// Rejects cross-site POSTs (via Sec-Fetch-Site / Origin) on top of the SameSite=Lax cookie.
	// Requests without those headers, like curl, pass through.
	csrf := http.NewCrossOriginProtection()

	return logRequests(securityHeaders(csrf.Handler(mux))), nil
}

func (s *Server) staticHandler(static fs.FS) http.Handler {
	fileServer := http.StripPrefix("/static/", http.FileServerFS(static))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case s.dev:
			w.Header().Set("Cache-Control", "no-store")
		case r.URL.Query().Has("v"), strings.HasPrefix(r.URL.Path, "/static/fonts/"):
			// Pages ask for ?v=<content hash>, and fonts never change, so these can be kept for good.
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		default:
			// Embedded files carry no modification time, so there is nothing to revalidate
			// against; "no-cache" keeps updates visible and these files are small.
			w.Header().Set("Cache-Control", "no-cache")
		}
		fileServer.ServeHTTP(w, r)
	})
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) { s.notFound(w, r) }

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if s.auth.Valid(r) {
		auth.Redirect(w, r, "/")
		return
	}
	s.r.page(w, http.StatusOK, "login", loginData{base: base{Title: "Sign in"}})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	username, password := r.PostFormValue("username"), r.PostFormValue("password")

	if !s.auth.CheckCredentials(username, password) {
		// Slows down guessing.
		time.Sleep(s.loginFailDelay)
		data := loginData{base: base{Title: "Sign in"}, Error: "Wrong username or password", Username: username}
		if r.Header.Get("HX-Request") == "true" {
			// htmx only swaps 2xx responses, so the re-rendered form goes out as 200.
			s.r.fragment(w, http.StatusOK, "login", "login_form", data)
			return
		}
		s.r.page(w, http.StatusUnauthorized, "login", data)
		return
	}

	s.auth.Issue(w)
	auth.Redirect(w, r, "/")
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.Clear(w)
	auth.Redirect(w, r, "/login")
}

type errorData struct {
	base
	Heading, Message string
}

// errorPage shows a friendly page (or a JSON error for the upload script). It is only used behind
// the session guard, so the page can carry the normal navigation bar.
func (s *Server) errorPage(w http.ResponseWriter, r *http.Request, status int, heading, message string) {
	if wantsJSON(r) {
		writeJSON(w, status, map[string]string{"error": message})
		return
	}
	s.r.page(w, status, "error", errorData{base: base{Title: heading, Nav: "other"}, Heading: heading, Message: message})
}

func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	s.errorPage(w, r, http.StatusNotFound, "Page not found", "There's nothing at this address. It may have been deleted.")
}

func (s *Server) internalError(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	s.errorPage(w, r, http.StatusInternalServerError, "Something went wrong", "Please try again. If it keeps happening, check the server log.")
}

// assetVersion hashes everything under static/, so asset URLs change exactly when a file does.
func assetVersion(fsys fs.FS) (string, error) {
	h := sha256.New()
	err := fs.WalkDir(fsys, "static", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}
		io.WriteString(h, path)
		h.Write(data)
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))[:10], err
}

// serverError is the last resort when even rendering a page failed.
func serverError(w http.ResponseWriter, err error) {
	slog.Error("render failed", "err", err)
	http.Error(w, "Internal server error", http.StatusInternalServerError)
}

// securityHeaders sets conservative defaults. There is no inline script or style anywhere in the
// templates, so the CSP can stay strict.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the underlying writer (flush, deadlines).
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		slog.Info("request", "method", r.Method, "path", r.URL.Path, "status", rec.status, "dur", time.Since(start).Round(time.Millisecond))
	})
}
