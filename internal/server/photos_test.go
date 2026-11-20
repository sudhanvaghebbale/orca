package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/sudhanva/orca/internal/config"
	"github.com/sudhanva/orca/internal/photos/phototest"
	"github.com/sudhanva/orca/internal/posts"
)

type filePart struct {
	field, name string
	data        []byte
}

func multipartRequest(t *testing.T, method, target string, fields url.Values, files []filePart, mutate ...func(*http.Request)) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, vs := range fields {
		for _, v := range vs {
			mw.WriteField(k, v)
		}
	}
	for _, f := range files {
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, f.field, f.name))
		h.Set("Content-Type", "application/octet-stream")
		part, err := mw.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}
		part.Write(f.data)
	}
	mw.Close()
	req := httptest.NewRequest(method, target, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	for _, m := range mutate {
		m(req)
	}
	return req
}

func (e testEnv) upload(t *testing.T, c *http.Cookie, target string, fields url.Values, files []filePart, mutate ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := multipartRequest(t, "POST", target, fields, files, mutate...)
	req.AddCookie(c)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func jsonAccept(r *http.Request) { r.Header.Set("Accept", "application/json") }

func photoPart(t *testing.T, name string, w, h int) filePart {
	return filePart{"photo", name, phototest.JPEG(t, w, h)}
}

var photoIDRe = regexp.MustCompile(`<img src="/photos/(\d+)/(?:thumb|full)\?v=`)

func photoIDs(html string) []string {
	var ids []string
	for _, m := range photoIDRe.FindAllStringSubmatch(html, -1) {
		ids = append(ids, m[1])
	}
	return ids
}

func fileCount(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func postIDFromLocation(t *testing.T, loc string) int64 {
	t.Helper()
	id, err := strconv.ParseInt(strings.TrimPrefix(loc, "/p/"), 10, 64)
	if err != nil {
		t.Fatalf("bad location %q", loc)
	}
	return id
}

func TestUploadCreatesPostFromPhotoAndServesIt(t *testing.T) {
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)

	// No caption and no date: the post takes its date from the photo's EXIF. GPS switch is off.
	upload := phototest.WithExif(phototest.JPEG(t, 2400, 1600), phototest.ExifSegment(1, true))
	rec := e.upload(t, c, "/new", url.Values{"caption": {""}, "date": {""}}, []filePart{{"photo", "IMG_1.jpg", upload}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	loc := rec.Header().Get("Location")

	detail := do(e.h, "GET", loc, nil, withCookie(c)).Body.String()
	if !strings.Contains(detail, "Tuesday, 17 November 2026 · 14:03") {
		t.Errorf("date not taken from EXIF: %s", detail)
	}
	ids := photoIDs(detail)
	if len(ids) != 1 {
		t.Fatalf("detail photos: %v", ids)
	}

	// Thumb and full are served as immutable JPEGs at the right sizes.
	thumb := do(e.h, "GET", "/photos/"+ids[0]+"/thumb", nil, withCookie(c))
	if thumb.Code != 200 || thumb.Header().Get("Content-Type") != "image/jpeg" || !strings.Contains(thumb.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("thumb: code=%d type=%q cache=%q", thumb.Code, thumb.Header().Get("Content-Type"), thumb.Header().Get("Cache-Control"))
	}
	if img, err := jpeg.Decode(thumb.Body); err != nil || img.Bounds().Dx() != 200 {
		t.Errorf("thumb decode: %v", err)
	}
	full := do(e.h, "GET", "/photos/"+ids[0]+"/full", nil, withCookie(c))
	if img, err := jpeg.Decode(full.Body); err != nil || img.Bounds().Dx() != 2000 {
		t.Errorf("full decode: %v", err)
	}
	if rec := do(e.h, "GET", "/photos/"+ids[0]+"/original", nil, withCookie(c)); rec.Code != 404 {
		t.Errorf("original served though not kept: %d", rec.Code)
	}
	for _, path := range []string{"/photos/" + ids[0] + "/bogus", "/photos/999/thumb", "/photos/abc/thumb"} {
		if rec := do(e.h, "GET", path, nil, withCookie(c)); rec.Code != 404 {
			t.Errorf("GET %s: %d", path, rec.Code)
		}
	}

	// Photos are not public.
	for _, kind := range []string{"thumb", "full", "original"} {
		rec := do(e.h, "GET", "/photos/"+ids[0]+"/"+kind, nil)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
			t.Errorf("unauthenticated %s: code=%d", kind, rec.Code)
		}
	}

	// GPS was dropped, the capture time kept, and only the two derived files are on disk.
	p, err := posts.Get(t.Context(), e.db, postIDFromLocation(t, loc))
	if err != nil || len(p.Photos) != 1 {
		t.Fatal(p, err)
	}
	if ph := p.Photos[0]; ph.Lat != nil || ph.Lon != nil || ph.TakenAt != phototest.TakenAt || ph.HasOriginal {
		t.Errorf("stored photo: %+v", ph)
	}
	if n := fileCount(t, e.uploads); n != 2 {
		t.Errorf("%d files on disk, want 2", n)
	}
}

func TestGPSStoredOnlyWhenSwitchedOn(t *testing.T) {
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)
	upload := phototest.WithExif(phototest.JPEG(t, 100, 100), phototest.ExifSegment(1, true))

	rec := e.upload(t, c, "/new", url.Values{"caption": {"with gps"}, "store_gps": {"on"}}, []filePart{{"photo", "a.jpg", upload}})
	p, err := posts.Get(t.Context(), e.db, postIDFromLocation(t, rec.Header().Get("Location")))
	if err != nil || len(p.Photos) != 1 || p.Photos[0].Lat == nil || p.Photos[0].Lon == nil {
		t.Fatalf("GPS not stored: %+v, %v", p.Photos, err)
	}
	if lat, lon := *p.Photos[0].Lat, *p.Photos[0].Lon; lat < phototest.Lat-0.001 || lat > phototest.Lat+0.001 || lon < phototest.Lon-0.001 || lon > phototest.Lon+0.001 {
		t.Errorf("GPS = %v, %v", lat, lon)
	}
}

func TestBrowserResizedUploadWithSeparateExif(t *testing.T) {
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)

	// What app.js sends: a resized JPEG with no EXIF, plus the original's EXIF as its own part.
	files := []filePart{
		photoPart(t, "resized.jpg", 600, 400),
		{"exif", "exif.jpg", phototest.ExifOnly(phototest.ExifSegment(1, true))},
	}
	rec := e.upload(t, c, "/new", url.Values{"caption": {"hi"}, "store_gps": {"on"}}, files, jsonAccept)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("code=%d type=%q body=%s", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	var out struct{ Redirect string }
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || !strings.HasPrefix(out.Redirect, "/p/") {
		t.Fatalf("body: %s", rec.Body.String())
	}
	p, err := posts.Get(t.Context(), e.db, postIDFromLocation(t, out.Redirect))
	if err != nil || p.Date != phototest.TakenAt || p.Photos[0].Lat == nil {
		t.Errorf("EXIF part not used: date=%q photos=%+v err=%v", p.Date, p.Photos, err)
	}
}

func TestKeepOriginalsAndCleanupOnDelete(t *testing.T) {
	e := newTestEnv(t, false, func(c *config.Config) { c.KeepOriginals = true })
	c := loginCookie(t, e.h)

	original := phototest.JPEG(t, 2400, 1600)
	rec := e.upload(t, c, "/new", url.Values{"caption": {"orig"}}, []filePart{{"photo", "big.jpg", original}})
	loc := rec.Header().Get("Location")
	detail := do(e.h, "GET", loc, nil, withCookie(c)).Body.String()
	ids := photoIDs(detail)
	if len(ids) != 1 || !strings.Contains(detail, "/original") {
		t.Fatalf("no original link: %s", detail)
	}

	got := do(e.h, "GET", "/photos/"+ids[0]+"/original", nil, withCookie(c))
	if got.Code != 200 || !bytes.Equal(got.Body.Bytes(), original) || got.Header().Get("Content-Type") != "image/jpeg" {
		t.Errorf("original: code=%d identical=%v type=%q", got.Code, bytes.Equal(got.Body.Bytes(), original), got.Header().Get("Content-Type"))
	}
	if n := fileCount(t, e.uploads); n != 3 {
		t.Errorf("%d files on disk, want 3", n)
	}

	do(e.h, "POST", loc+"/delete", nil, withCookie(c))
	if n := fileCount(t, e.uploads); n != 0 {
		t.Errorf("%d files left after deleting the post", n)
	}
}

func TestBadUploadsRejectedWithoutResidue(t *testing.T) {
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)

	// A good photo followed by a bad one: the post is refused and the good file is cleaned up too.
	files := []filePart{photoPart(t, "ok.jpg", 100, 100), {"photo", "notes.txt", []byte("just some text")}}
	rec := e.upload(t, c, "/new", url.Values{"caption": {"keep my text"}}, files)
	body := rec.Body.String()
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(body, "notes.txt") || !strings.Contains(body, "not a supported image") ||
		!strings.Contains(body, "keep my text") {
		t.Errorf("html: code=%d body=%s", rec.Code, body)
	}

	rec = e.upload(t, c, "/new", url.Values{"caption": {"x"}}, files, jsonAccept)
	var out struct{ Error string }
	json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(out.Error, "notes.txt") {
		t.Errorf("json: code=%d body=%s", rec.Code, rec.Body.String())
	}

	if n := fileCount(t, e.uploads); n != 0 {
		t.Errorf("%d files left on disk", n)
	}
	if list, _, _ := posts.List(t.Context(), e.db, posts.Filter{}, nil, 10); len(list) != 0 {
		t.Errorf("%d posts created", len(list))
	}
}

func TestUploadTooLarge(t *testing.T) {
	e := newTestEnv(t, false, func(c *config.Config) { c.MaxUploadMB = 1 })
	c := loginCookie(t, e.h)
	rec := e.upload(t, c, "/new", url.Values{"caption": {"x"}}, []filePart{{"photo", "huge.jpg", make([]byte, 2<<20)}}, jsonAccept)
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "1 MB") {
		t.Errorf("code=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestEditAddsAndRemovesPhotos(t *testing.T) {
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)

	rec := e.upload(t, c, "/new", url.Values{"caption": {""}}, []filePart{photoPart(t, "a.jpg", 80, 80), photoPart(t, "b.jpg", 90, 90)})
	loc := rec.Header().Get("Location")
	before := photoIDs(do(e.h, "GET", loc, nil, withCookie(c)).Body.String())
	if len(before) != 2 || fileCount(t, e.uploads) != 4 {
		t.Fatalf("setup: %v files=%d", before, fileCount(t, e.uploads))
	}

	// The edit form offers each photo for removal.
	form := do(e.h, "GET", loc+"/edit", nil, withCookie(c)).Body.String()
	if !strings.Contains(form, `name="remove" value="`+before[0]+`"`) {
		t.Error("edit form lacks a remove checkbox")
	}

	// Remove the first photo and add a new one in the same save.
	fields := url.Values{"caption": {""}, "date": {"2026-11-17T14:03"}, "remove": {before[0]}}
	rec = e.upload(t, c, loc, fields, []filePart{photoPart(t, "c.jpg", 70, 70)})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("edit: code=%d body=%s", rec.Code, rec.Body.String())
	}
	after := photoIDs(do(e.h, "GET", loc, nil, withCookie(c)).Body.String())
	if len(after) != 2 || after[0] != before[1] || after[1] == before[0] {
		t.Errorf("photos after edit: %v (before %v)", after, before)
	}
	if n := fileCount(t, e.uploads); n != 4 {
		t.Errorf("%d files on disk after swap, want 4", n)
	}

	// Removing everything from a caption-less post is refused and changes nothing.
	fields = url.Values{"caption": {""}, "date": {"2026-11-17T14:03"}, "remove": {after[0], after[1]}}
	rec = e.upload(t, c, loc, fields, nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "caption or at least one photo") {
		t.Errorf("empty edit: code=%d", rec.Code)
	}
	if again := photoIDs(do(e.h, "GET", loc, nil, withCookie(c)).Body.String()); len(again) != 2 || fileCount(t, e.uploads) != 4 {
		t.Errorf("refused edit changed things: %v files=%d", again, fileCount(t, e.uploads))
	}
}

func TestFeedCardIsASwipeableCarousel(t *testing.T) {
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)
	var files []filePart
	for i := 0; i < 6; i++ {
		files = append(files, photoPart(t, fmt.Sprintf("p%d.jpg", i), 40, 40))
	}
	e.upload(t, c, "/new", url.Values{"caption": {"six"}}, files)
	e.upload(t, c, "/new", url.Values{"caption": {"one"}, "date": {"2020-01-01T00:00"}}, []filePart{photoPart(t, "wide.jpg", 160, 90)})

	feed := do(e.h, "GET", "/", nil, withCookie(c)).Body.String()
	// Every photo is a slide, with a count and one dot each.
	if n := strings.Count(feed, `class="slide"`); n != 7 {
		t.Errorf("%d slides, want 7", n)
	}
	if !strings.Contains(feed, `<span class="count">1/6</span>`) || strings.Count(feed, "<i") < 6 {
		t.Error("count or dots missing")
	}
	// The frame follows the first photo: square for the first post, 16:9 for the wide one.
	if !strings.Contains(feed, `class="carousel r-11"`) || !strings.Contains(feed, `class="carousel r-169"`) {
		t.Error("aspect classes wrong")
	}
	// A single photo gets no count or dots.
	if strings.Count(feed, `class="count"`) != 1 {
		t.Error("single-photo post shows a count")
	}
}

func TestMemoryPageHasViewerAndBackLink(t *testing.T) {
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)
	loc := e.upload(t, c, "/new", url.Values{"caption": {"Sunset"}, "tags": {"beach"}}, []filePart{photoPart(t, "a.jpg", 50, 50), photoPart(t, "b.jpg", 50, 50)}).Header().Get("Location")

	body := do(e.h, "GET", loc, nil, withCookie(c)).Body.String()
	for _, want := range []string{`data-back`, `<span class="topbar-title">Memory</span>`, `<dialog id="lightbox" class="viewer"`, `data-lb-count`,
		`data-lb="prev"`, `data-lb="next"`, `<p class="v-cap">Sunset <a class="tag" href="/tag/beach">#beach</a></p>`, `data-lightbox`} {
		if !strings.Contains(body, want) {
			t.Errorf("memory page lacks %q", want)
		}
	}
	// Photos on this page load at display size; the feed uses thumbnails.
	if !strings.Contains(body, `<img src="/photos/1/full?v=`) {
		t.Error("memory page does not use the display-size photo")
	}
}
