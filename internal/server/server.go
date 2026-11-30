// Package server wires Orca's routes, middleware and page handlers together.
package server

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strconv"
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
	limiter        *auth.Limiter
	// ingest bounds how many photos are decoded at once. Decoding a large image takes hundreds of
	// megabytes, so unlimited parallel uploads could exhaust memory.
	ingest chan struct{}
}

const (
	// Sign-in lockout: this many wrong passwords from one client, or from all clients together,
	// within the window blocks further attempts until the oldest one ages out.
	loginFailuresPerClient = 8
	loginFailuresOverall   = 100
	loginFailureWindow     = 15 * time.Minute

	maxConcurrentIngests = 2
)

func init() {
	// Go's table has no entry for .webmanifest, so the manifest would be served as text/plain.
	mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

// base is embedded in every page's template data; layout.html reads all of its fields.
type base struct {
	Title string
	// App turns on the page chrome: the header with the search box and the view switch. The sign-in
	// page has none.
	App bool
	// Query and Grid are the current search and view, so the header can show and keep them.
	Query string
	Grid  bool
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
	r, err := newRenderer(assets, dev, version, "login", "feed", "post", "post_form", "error")
	if err != nil {
		return nil, err
	}
	return &Server{cfg: cfg, db: db, store: store, auth: am, r: r, assets: assets, dev: dev, loginFailDelay: 500 * time.Millisecond,
		limiter: auth.NewLimiter(loginFailuresPerClient, loginFailuresOverall, loginFailureWindow),
		ingest:  make(chan struct{}, maxConcurrentIngests),
	}, nil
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

	h := securityHeaders(s.cfg.CookieSecure, csrf.Handler(mux))
	if s.cfg.LANOnly {
		h = lanOnly(h)
	}
	return logRequests(h), nil
}

func (s *Server) staticHandler(static fs.FS) http.Handler {
	fileServer := http.StripPrefix("/static/", http.FileServerFS(static))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only files are served; a directory URL would otherwise list its contents.
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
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
	client := s.clientKey(r)

	// While locked out the password isn't even checked, so a lucky guess learns nothing.
	if ok, wait := s.limiter.Allow(client); !ok {
		slog.Warn("sign-in blocked", "client", client, "retry_in", wait.Round(time.Second))
		minutes := int(wait/time.Minute) + 1
		msg := fmt.Sprintf("Too many failed attempts. Try again in %d minute", minutes)
		if minutes != 1 {
			msg += "s"
		}
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		s.loginError(w, r, http.StatusTooManyRequests, msg+".", username)
		return
	}

	if !s.auth.CheckCredentials(username, password) {
		s.limiter.Fail(client)
		slog.Warn("sign-in failed", "client", client)
		// Slows down guessing.
		time.Sleep(s.loginFailDelay)
		s.loginError(w, r, http.StatusUnauthorized, "Wrong username or password", username)
		return
	}
	s.limiter.Succeed(client)

	s.auth.Issue(w)
	auth.Redirect(w, r, "/")
}

// loginError shows the sign-in form again with a message. htmx only swaps 2xx responses, so for
// htmx the re-rendered form goes out as 200; ordinary requests get the real status.
func (s *Server) loginError(w http.ResponseWriter, r *http.Request, status int, msg, username string) {
	data := loginData{base: base{Title: "Sign in"}, Error: msg, Username: username}
	if r.Header.Get("HX-Request") == "true" {
		s.r.fragment(w, http.StatusOK, "login", "login_form", data)
		return
	}
	s.r.page(w, status, "login", data)
}

// clientKey identifies who is signing in, for the rate limit. Behind a trusted reverse proxy that is
// the last X-Forwarded-For entry (the address the proxy itself saw; earlier entries can be forged by
// the client); otherwise it is the connection's own address.
func (s *Server) clientKey(r *http.Request) string {
	if s.cfg.TrustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			last := xff[strings.LastIndex(xff, ",")+1:]
			if ip := strings.TrimSpace(last); ip != "" {
				return ip
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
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
	s.r.page(w, status, "error", errorData{base: base{Title: heading, App: true}, Heading: heading, Message: message})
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

// lanOnly answers 403 to anyone not connecting from a private network. It looks only at the TCP peer
// address, never at X-Forwarded-For, which a client could forge.
func lanOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLocalPeer(r.RemoteAddr) {
			http.Error(w, "Orca is only available on the home network.", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isLocalPeer reports whether a "host:port" address is loopback, private (10/8, 172.16/12,
// 192.168/16, fc00::/7) or link-local.
func isLocalPeer(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	return addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast()
}

// securityHeaders sets conservative defaults. There is no inline script or style anywhere in the
// templates, so the CSP can stay strict.
//
// Cache-Control defaults to no-store so pages (which show private memories) are never written to
// the browser's disk cache; the handlers for static files and photos override it with their own.
// HSTS is sent only when the site is configured for HTTPS.
func securityHeaders(secure bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; frame-ancestors 'none'; base-uri 'self'; form-action 'self'; object-src 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=(), interest-cohort=()")
		h.Set("Cache-Control", "no-store")
		if secure {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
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
