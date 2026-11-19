// Package server wires Orca's routes, middleware and page handlers together.
package server

import (
	"database/sql"
	"io/fs"
	"log/slog"
	"net/http"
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

// base is embedded in every page's template data; layout.html reads .Title.
type base struct{ Title string }

type loginData struct {
	base
	Error    string
	Username string
}

func New(cfg *config.Config, db *sql.DB, store *photos.Store, am *auth.Manager, assets fs.FS, dev bool) (*Server, error) {
	r, err := newRenderer(assets, dev, "login", "feed", "post", "post_form")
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
	protected.HandleFunc("GET /new", s.handleNewForm)
	protected.HandleFunc("POST /new", s.handleCreate)
	protected.HandleFunc("GET /p/{id}", s.handlePost)
	protected.HandleFunc("GET /p/{id}/edit", s.handleEditForm)
	protected.HandleFunc("POST /p/{id}", s.handleUpdate)
	protected.HandleFunc("POST /p/{id}/delete", s.handleDelete)
	protected.HandleFunc("GET /photos/{id}/{kind}", s.handlePhoto)
	protected.HandleFunc("POST /logout", s.handleLogout)
	protected.HandleFunc("/", s.handleNotFound)

	mux := http.NewServeMux()
	mux.Handle("GET /static/", s.staticHandler(static))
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
		// Embedded files carry no modification time, so there are no validators to revalidate
		// against; "no-cache" keeps updates visible immediately and the assets are tiny.
		if s.dev {
			w.Header().Set("Cache-Control", "no-store")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		fileServer.ServeHTTP(w, r)
	})
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "Not found", http.StatusNotFound)
}

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if s.auth.Valid(r) {
		auth.Redirect(w, r, "/")
		return
	}
	s.r.page(w, http.StatusOK, "login", loginData{base: base{"Sign in"}})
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
		data := loginData{base: base{"Sign in"}, Error: "Wrong username or password", Username: username}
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
