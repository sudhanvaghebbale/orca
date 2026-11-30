package server

import (
	"bytes"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"sync"
)

// renderer parses templates/layout.html together with one page file. In dev mode it re-parses on
// every request so template edits show up on refresh; otherwise each page is parsed once.
type renderer struct {
	fsys    fs.FS
	dev     bool
	version string // content hash of web/static, appended to asset URLs so they can be cached forever

	mu    sync.Mutex
	cache map[string]*template.Template
}

func newRenderer(fsys fs.FS, dev bool, version string, pages ...string) (*renderer, error) {
	r := &renderer{fsys: fsys, dev: dev, version: version, cache: map[string]*template.Template{}}
	// Parse everything up front so a broken template fails at startup, not on first request.
	for _, p := range pages {
		if _, err := r.parse(p); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func (r *renderer) parse(page string) (*template.Template, error) {
	funcs := template.FuncMap{
		// asset("/static/app.js") -> "/static/app.js?v=<hash>": the URL changes whenever the file does.
		"asset":   func(path string) string { return path + "?v=" + r.version },
		"feedURL": feedURL,
		// duration(75) -> "1:15"
		"duration": func(secs int) string { return fmt.Sprintf("%d:%02d", secs/60, secs%60) },
	}
	t, err := template.New(page).Funcs(funcs).ParseFS(r.fsys, "templates/layout.html", "templates/"+page+".html")
	if err != nil {
		return nil, fmt.Errorf("parse template %q: %w", page, err)
	}
	return t, nil
}

func (r *renderer) get(page string) (*template.Template, error) {
	if r.dev {
		return r.parse(page)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if t, ok := r.cache[page]; ok {
		return t, nil
	}
	t, err := r.parse(page)
	if err != nil {
		return nil, err
	}
	r.cache[page] = t
	return t, nil
}

// page renders the full document for page (layout + page content).
func (r *renderer) page(w http.ResponseWriter, status int, page string, data any) {
	r.exec(w, status, page, "layout", data)
}

// show renders a page, or only its "main" block when htmx is loading it into the dialog.
func (r *renderer) show(w http.ResponseWriter, req *http.Request, status int, page string, data any) {
	if req.Header.Get("HX-Request") == "true" {
		r.exec(w, status, page, "main", data)
		return
	}
	r.page(w, status, page, data)
}

// fragment renders one named {{define}} block from page, for htmx partial swaps.
func (r *renderer) fragment(w http.ResponseWriter, status int, page, block string, data any) {
	r.exec(w, status, page, block, data)
}

func (r *renderer) exec(w http.ResponseWriter, status int, page, name string, data any) {
	t, err := r.get(page)
	if err != nil {
		serverError(w, err)
		return
	}
	// Render to a buffer first so a template error can't leave the client with half a page.
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, name, data); err != nil {
		serverError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	buf.WriteTo(w)
}
