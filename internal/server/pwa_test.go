package server

import (
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

func TestPWAFilesArePublicAndWellFormed(t *testing.T) {
	forBothAssetSources(t, func(t *testing.T, h http.Handler) {
		rec := do(h, "GET", "/static/manifest.webmanifest", nil)
		if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/manifest+json" {
			t.Fatalf("manifest: code=%d type=%q", rec.Code, rec.Header().Get("Content-Type"))
		}
		var m struct {
			Name, Display string
			StartURL      string `json:"start_url"`
			Scope         string
			Icons         []struct{ Src, Sizes, Type, Purpose string }
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatalf("manifest is not JSON: %v", err)
		}
		if m.Name != "Orca" || m.StartURL != "/" || m.Scope != "/" || m.Display != "standalone" {
			t.Errorf("manifest basics: %+v", m)
		}

		// Installability needs a 192 and a 512 icon, and every declared icon must exist at its size.
		have := map[string]bool{}
		maskable := false
		for _, ic := range m.Icons {
			r := do(h, "GET", ic.Src, nil)
			if r.Code != 200 || r.Header().Get("Content-Type") != "image/png" {
				t.Errorf("icon %s: code=%d type=%q", ic.Src, r.Code, r.Header().Get("Content-Type"))
				continue
			}
			cfg, err := png.DecodeConfig(r.Body)
			if err != nil || fmt.Sprintf("%dx%d", cfg.Width, cfg.Height) != ic.Sizes {
				t.Errorf("icon %s declared %s, is %dx%d (%v)", ic.Src, ic.Sizes, cfg.Width, cfg.Height, err)
			}
			have[ic.Sizes] = true
			maskable = maskable || ic.Purpose == "maskable"
		}
		if !have["192x192"] || !have["512x512"] || !maskable {
			t.Errorf("icons incomplete: %v maskable=%v", have, maskable)
		}

		for _, path := range []string{"/static/icons/apple-touch-icon.png", "/static/offline.html"} {
			if r := do(h, "GET", path, nil); r.Code != 200 {
				t.Errorf("GET %s: %d", path, r.Code)
			}
		}
	})
}

func TestServiceWorkerServedFromRoot(t *testing.T) {
	forBothAssetSources(t, func(t *testing.T, h http.Handler) {
		rec := do(h, "GET", "/sw.js", nil) // no session: it must be reachable before login
		if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Type"), "javascript") {
			t.Fatalf("code=%d type=%q", rec.Code, rec.Header().Get("Content-Type"))
		}
		if rec.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("sw.js Cache-Control = %q: browsers must always re-check it", rec.Header().Get("Cache-Control"))
		}
		if !strings.Contains(rec.Body.String(), "addEventListener('fetch'") {
			t.Error("not the service worker")
		}
	})
}

var versionedRe = regexp.MustCompile(`(?:href|src)="(/static/[a-z.]+\?v=([0-9a-f]{10}))"`)

func TestPagesReferenceVersionedAssets(t *testing.T) {
	h := newTestServer(t, false)
	body := do(h, "GET", "/login", nil).Body.String()

	for _, want := range []string{
		`rel="manifest" href="/static/manifest.webmanifest"`,
		`rel="apple-touch-icon" href="/static/icons/apple-touch-icon.png"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("login page lacks %q", want)
		}
	}
	found := versionedRe.FindAllStringSubmatch(body, -1)
	if len(found) != 4 { // stylesheet, htmx, app.js, and the sign-in artwork script
		t.Fatalf("versioned asset links = %v", found)
	}

	for _, m := range found {
		rec := do(h, "GET", m[1], nil)
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
			t.Errorf("%s: code=%d cache=%q", m[1], rec.Code, rec.Header().Get("Cache-Control"))
		}
	}
	// Without ?v the file must stay revalidated, since its URL says nothing about its content.
	if cc := do(h, "GET", "/static/styles.css", nil).Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("unversioned Cache-Control = %q", cc)
	}

	// Dev mode never caches, so edits show on refresh.
	dev := newTestServer(t, true)
	if cc := do(dev, "GET", found[0][1], nil).Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("dev Cache-Control = %q", cc)
	}
}

func TestAssetVersionTracksStaticContent(t *testing.T) {
	files := func(css string) fstest.MapFS {
		return fstest.MapFS{
			"static/styles.css": {Data: []byte(css)},
			"static/app.js":     {Data: []byte("js")},
			"templates/x.html":  {Data: []byte("not part of the version")},
		}
	}
	a, _ := assetVersion(files("a{}"))
	same, _ := assetVersion(files("a{}"))
	b, _ := assetVersion(files("b{}"))
	if a != same || a == b || len(a) != 10 {
		t.Errorf("versions: a=%q same=%q b=%q", a, same, b)
	}
	other := files("a{}")
	other["templates/x.html"] = &fstest.MapFile{Data: []byte("changed")}
	if v, _ := assetVersion(other); v != a {
		t.Error("template changes should not change the asset version")
	}
}

func TestErrorPages(t *testing.T) {
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)

	for _, path := range []string{"/nope", "/p/999", "/p/abc", "/p/999/edit"} {
		rec := do(e.h, "GET", path, nil, withCookie(c))
		body := rec.Body.String()
		if rec.Code != 404 || !strings.Contains(body, "Page not found") || !strings.Contains(body, "Back to your memories") ||
			!strings.Contains(body, `class="tabbar"`) {
			t.Errorf("GET %s: code=%d body=%q", path, rec.Code, body)
		}
	}

	// The upload script asks for JSON and gets a JSON error, not a page.
	rec := do(e.h, "GET", "/nope", nil, withCookie(c), jsonAccept)
	if rec.Code != 404 || rec.Header().Get("Content-Type") != "application/json" {
		t.Errorf("json 404: code=%d type=%q", rec.Code, rec.Header().Get("Content-Type"))
	}

	// A failing database gives a friendly page and never leaks the underlying error.
	e.db.Close()
	rec = do(e.h, "GET", "/", nil, withCookie(c))
	body := rec.Body.String()
	if rec.Code != 500 || !strings.Contains(body, "Something went wrong") || strings.Contains(strings.ToLower(body), "sql") {
		t.Errorf("500: code=%d body=%q", rec.Code, body)
	}
}

// SQLite hands a deleted row's id to the next insert. Photo URLs are cached for a year, so without
// a per-file component a new photo could show the deleted one's picture.
func TestPhotoURLsDifferEvenWhenIDsAreReused(t *testing.T) {
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)
	thumb := regexp.MustCompile(`<img src="/photos/(\d+)/(?:thumb|full)\?v=([0-9a-f]+)`)

	first := e.upload(t, c, "/new", url.Values{"caption": {"one"}}, []filePart{photoPart(t, "a.jpg", 60, 60)}).Header().Get("Location")
	a := thumb.FindStringSubmatch(do(e.h, "GET", first, nil, withCookie(c)).Body.String())
	do(e.h, "POST", first+"/delete", nil, withCookie(c))

	second := e.upload(t, c, "/new", url.Values{"caption": {"two"}}, []filePart{photoPart(t, "b.jpg", 60, 60)}).Header().Get("Location")
	b := thumb.FindStringSubmatch(do(e.h, "GET", second, nil, withCookie(c)).Body.String())

	if a == nil || b == nil {
		t.Fatalf("thumb URLs not found: %v %v", a, b)
	}
	if a[1] != b[1] {
		t.Fatalf("expected SQLite to reuse photo id %s, got %s: update this test's premise", a[1], b[1])
	}
	if a[2] == b[2] {
		t.Errorf("photo %s has the same URL for different files: %s", a[1], a[0])
	}
}
