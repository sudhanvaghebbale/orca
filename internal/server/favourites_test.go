package server

import (
	"net/http"
	"net/url"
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
	for _, want := range []string{`name="on" value="1"`, `aria-pressed="false"`, `aria-label="Add to favourites"`} {
		if !strings.Contains(feed, want) {
			t.Errorf("feed lacks %q", want)
		}
	}
	if strings.Contains(feed, "heart on") {
		t.Error("heart is on with no favourites")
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

	// It sticks: the feed and the memory dialog both show it on.
	_, feed = get(t, h, c, "/")
	_, memory := get(t, h, c, "/p/"+id)
	if !strings.Contains(feed, `class="icon-btn heart on"`) || !strings.Contains(memory, `class="icon-btn heart on"`) {
		t.Error("favourite did not stick")
	}

	// Turn it off again; repeating is harmless.
	for i := 0; i < 2; i++ {
		if rec := do(h, "POST", "/p/"+id+"/favourite", url.Values{"on": {"0"}}, withCookie(c), htmx); rec.Code != 200 || strings.Contains(rec.Body.String(), "heart on") {
			t.Errorf("turn off #%d: code=%d", i, rec.Code)
		}
	}
	if _, feed = get(t, h, c, "/"); strings.Contains(feed, "heart on") {
		t.Error("favourite did not clear")
	}
}

func TestToggleFavouriteWithoutJavaScript(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	id := postID(t, createPost(t, h, c, "Sunset", "2026-11-17T18:00", "beach"))

	// Back to the page you were on (path and query), when it is this site.
	res := favourite(h, c, id, "1", func(r *http.Request) { r.Header.Set("Referer", "http://example.com/?q=beach&view=grid") })
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/?q=beach&view=grid" {
		t.Errorf("same-site referer: %d -> %q", res.StatusCode, res.Header.Get("Location"))
	}
	// A referer from elsewhere, or one built to look like a path, is never followed.
	for _, ref := range []string{"https://evil.example/steal", "http://example.com//evil.example/x", "not a url", ""} {
		res := favourite(h, c, id, "0", func(r *http.Request) {
			if ref != "" {
				r.Header.Set("Referer", ref)
			}
		})
		if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/" {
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
