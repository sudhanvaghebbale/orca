package server

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func postID(t *testing.T, loc string) string {
	return strconv.FormatInt(postIDFromLocation(t, loc), 10)
}

func favourite(h http.Handler, c *http.Cookie, id, on string, mutate ...func(*http.Request)) *http.Response {
	m := append([]func(*http.Request){withCookie(c)}, mutate...)
	return do(h, "POST", "/p/"+id+"/favourite", url.Values{"on": {on}}, m...).Result()
}

func TestToggleFavouriteWithHTMX(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	id := postID(t, createPost(t, h, c, "Sunset", "2026-11-17T18:00", "beach"))

	// The feed starts with an empty heart that would turn it on.
	_, feed := get(t, h, c, "/")
	for _, want := range []string{`id="heart-` + id + `"`, `name="on" value="1"`, `aria-pressed="false"`, `aria-label="Add to favourites"`} {
		if !strings.Contains(feed, want) {
			t.Errorf("feed lacks %q", want)
		}
	}
	if strings.Contains(feed, "heart on") || strings.Contains(feed, `Favourites</span>`) {
		t.Error("heart is on, or the Favourites circle shows, with no favourites")
	}

	// htmx gets just the new button, which would turn it back off.
	rec := do(h, "POST", "/p/"+id+"/favourite", url.Values{"on": {"1"}}, withCookie(c), htmx)
	body := rec.Body.String()
	if rec.Code != 200 || strings.Contains(body, "<html") {
		t.Fatalf("code=%d body=%s", rec.Code, body)
	}
	for _, want := range []string{`class="icon-btn heart on"`, `aria-pressed="true"`, `name="on" value="0"`, `aria-label="Remove from favourites"`, `hx-post="/p/` + id + `/favourite"`} {
		if !strings.Contains(body, want) {
			t.Errorf("fragment lacks %q", want)
		}
	}

	// It sticks: the feed and the memory page both show it on, and the Favourites circle appears.
	_, feed = get(t, h, c, "/")
	_, memory := get(t, h, c, "/p/"+id)
	if !strings.Contains(feed, `class="icon-btn heart on"`) || !strings.Contains(memory, `class="icon-btn heart on"`) {
		t.Error("favourite did not stick")
	}
	if !strings.Contains(feed, `<a class="hl" href="/?fav=1">`) {
		t.Error("no Favourites circle once there is a favourite")
	}

	// Turn it off again; repeating is harmless.
	for i := 0; i < 2; i++ {
		if rec := do(h, "POST", "/p/"+id+"/favourite", url.Values{"on": {"0"}}, withCookie(c), htmx); rec.Code != 200 || strings.Contains(rec.Body.String(), "heart on") {
			t.Errorf("turn off #%d: code=%d", i, rec.Code)
		}
	}
	if _, feed = get(t, h, c, "/"); strings.Contains(feed, "heart on") || strings.Contains(feed, `href="/?fav=1"`) {
		t.Error("favourite did not clear")
	}
}

func TestToggleFavouriteWithoutJavaScript(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	id := postID(t, createPost(t, h, c, "Sunset", "2026-11-17T18:00", "beach"))

	// Back to the page you were on (path and query), when it is this site.
	res := favourite(h, c, id, "1", func(r *http.Request) { r.Header.Set("Referer", "http://example.com/tag/beach?month=2026-11") })
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/tag/beach?month=2026-11" {
		t.Errorf("same-site referer: %d -> %q", res.StatusCode, res.Header.Get("Location"))
	}
	// A referer from elsewhere, or one built to look like a path, is never followed.
	for _, ref := range []string{"https://evil.example/steal", "http://example.com//evil.example/x", "not a url", ""} {
		res := favourite(h, c, id, "0", func(r *http.Request) {
			if ref != "" {
				r.Header.Set("Referer", ref)
			}
		})
		if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/p/"+id {
			t.Errorf("referer %q: %d -> %q", ref, res.StatusCode, res.Header.Get("Location"))
		}
	}
}

func TestFavouriteRejectsBadRequests(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	id := postID(t, createPost(t, h, c, "x", "2026-11-17T18:00", ""))

	for _, on := range []string{"", "2", "yes", "true"} {
		if res := favourite(h, c, id, on); res.StatusCode != 400 {
			t.Errorf("on=%q: %d", on, res.StatusCode)
		}
	}
	for _, bad := range []string{"999", "abc", "0", "-1"} {
		if res := favourite(h, c, bad, "1"); res.StatusCode != 404 {
			t.Errorf("id %q: %d", bad, res.StatusCode)
		}
	}
	if rec := do(h, "POST", "/p/"+id+"/favourite", url.Values{"on": {"1"}}); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Errorf("signed out: %d", rec.Code)
	}
	// Another site can't set a heart.
	rec := do(h, "POST", "/p/"+id+"/favourite", url.Values{"on": {"1"}}, withCookie(c), func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") })
	if rec.Code != http.StatusForbidden {
		t.Errorf("cross-origin: %d", rec.Code)
	}
	if _, body := get(t, h, c, "/p/"+id); strings.Contains(body, "heart on") {
		t.Error("a rejected request still set the heart")
	}
}

func TestFavouritesFilter(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	a := postID(t, createPost(t, h, c, "Sunset at the pier", "2026-11-17T18:00", "beach"))
	createPost(t, h, c, "Coffee with Ana", "2026-10-05T09:00", "friends")
	cl := postID(t, createPost(t, h, c, "Beach cleanup", "2026-10-20T10:00", "beach"))
	favourite(h, c, a, "1")
	favourite(h, c, cl, "1")

	_, body := get(t, h, c, "/?fav=1")
	if got := captions(body); strings.Join(got, "|") != "Sunset at the pier|Beach cleanup" {
		t.Errorf("favourites: %v", got)
	}
	for _, want := range []string{`aria-label="Remove filter Favourites"`, `<a class="hl" href="/?fav=1" aria-current="page">`, "<title>Favourites · Orca</title>"} {
		if !strings.Contains(body, want) {
			t.Errorf("favourites page lacks %q", want)
		}
	}
	if strings.Contains(body, `<a class="hl" href="/" aria-current="page">`) {
		t.Error("All is active on the favourites page")
	}
	// The chip removes only itself; the heart-only filter combines with the others.
	_, both := get(t, h, c, "/?fav=1&q=cleanup&month=2026-10")
	if got := captions(both); strings.Join(got, "|") != "Beach cleanup" {
		t.Errorf("combined: %v", got)
	}
	for _, want := range []string{`href="/?month=2026-10&amp;q=cleanup"`, `href="/?fav=1&amp;month=2026-10"`, `href="/?fav=1&amp;q=cleanup"`} {
		if !strings.Contains(both, want) {
			t.Errorf("combined chips lack %q", want)
		}
	}
	// A tag page can be narrowed to favourites too.
	_, tag := get(t, h, c, "/tag/beach?fav=1")
	if len(captions(tag)) != 2 || !strings.Contains(tag, `href="/tag/beach"`) {
		t.Errorf("tag favourites: %v", captions(tag))
	}
	_, friends := get(t, h, c, "/tag/friends?fav=1")
	if len(captions(friends)) != 0 || !strings.Contains(friends, "No memories match.") {
		t.Error("friends has no favourites")
	}

	// Month headings count only favourites.
	if !strings.Contains(body, "<small>1 memory</small>") || strings.Contains(body, "<small>2 memories</small>") {
		t.Error("month counts ignore the favourites filter")
	}

	// The archive filters the same way and remembers it across the search form and the month picker.
	_, arch := get(t, h, c, "/archive?fav=1")
	if countTiles(arch) != 2 || !strings.Contains(arch, `<input type="hidden" name="fav" value="1">`) || !strings.Contains(arch, `aria-label="Remove filter Favourites"`) {
		t.Errorf("archive favourites: %d tiles", countTiles(arch))
	}

	// Editing a favourite does not unmark it.
	do(h, "POST", "/p/"+a, postForm("Sunset, edited", "2026-11-17T18:00", "beach"), withCookie(c))
	if _, memory := get(t, h, c, "/p/"+a); !strings.Contains(memory, `class="icon-btn heart on"`) {
		t.Error("editing cleared the heart")
	}
}

func TestFavouritesPaginate(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	for i := 0; i < 25; i++ {
		id := postID(t, createPost(t, h, c, fmt.Sprintf("fav-%02d", i), fmt.Sprintf("2026-03-%02dT10:00", i+1), ""))
		favourite(h, c, id, "1")
		createPost(t, h, c, fmt.Sprintf("plain-%02d", i), fmt.Sprintf("2026-03-%02dT11:00", i+1), "")
	}

	_, first := get(t, h, c, "/?fav=1")
	m := regexp.MustCompile(`hx-get="([^"]+)"`).FindStringSubmatch(first)
	if len(captions(first)) != 20 || m == nil || !strings.Contains(m[1], "fav=1") {
		t.Fatalf("page 1: %d posts, sentinel %v", len(captions(first)), m)
	}
	rec := do(h, "GET", strings.ReplaceAll(m[1], "&amp;", "&"), nil, withCookie(c), htmx)
	rest := captions(rec.Body.String())
	if len(rest) != 5 || strings.Contains(rec.Body.String(), "plain-") {
		t.Errorf("page 2: %d posts (%v)", len(rest), rest)
	}
}
