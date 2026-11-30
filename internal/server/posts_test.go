package server

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func postForm(caption, date, tags string) url.Values {
	return url.Values{"caption": {caption}, "location": {"Lisbon"}, "date": {date}, "tags": {tags}}
}

func createPost(t *testing.T, h http.Handler, c *http.Cookie, caption, date, tags string) string {
	t.Helper()
	rec := do(h, "POST", "/new", postForm(caption, date, tags), withCookie(c))
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/#m") {
		t.Fatalf("create %q: code=%d loc=%q body=%s", caption, rec.Code, loc, rec.Body.String())
	}
	return "/p/" + strings.TrimPrefix(loc, "/#m") // the memory's own address
}

func TestPostLifecycle(t *testing.T) {
	forBothAssetSources(t, func(t *testing.T, h http.Handler) {
		c := loginCookie(t, h)

		// Form pages need a session.
		if rec := do(h, "GET", "/new", nil); rec.Code != http.StatusSeeOther {
			t.Errorf("GET /new unauthenticated: %d", rec.Code)
		}
		if rec := do(h, "GET", "/new", nil, withCookie(c)); rec.Code != 200 || !strings.Contains(rec.Body.String(), `type="datetime-local"`) {
			t.Fatalf("GET /new: %d", rec.Code)
		}

		loc := createPost(t, h, c, "Sunset at the pier", "2026-11-17T18:30", "Beach, #golden-hour")

		rec := do(h, "GET", loc, nil, withCookie(c))
		body := rec.Body.String()
		for _, want := range []string{"Sunset at the pier", "Lisbon", "Tuesday, 17 November 2026 · 18:30", "#beach", "#golden-hour"} {
			if !strings.Contains(body, want) {
				t.Errorf("detail missing %q", want)
			}
		}

		// Edit form is prefilled, and saving changes the post.
		rec = do(h, "GET", loc+"/edit", nil, withCookie(c))
		if !strings.Contains(rec.Body.String(), "Sunset at the pier") || !strings.Contains(rec.Body.String(), `value="2026-11-17T18:30"`) {
			t.Errorf("edit form not prefilled")
		}
		rec = do(h, "POST", loc, postForm("Sunrise instead", "2026-11-18T06:10", "morning"), withCookie(c))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/#m"+strings.TrimPrefix(loc, "/p/") {
			t.Fatalf("update: code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
		body = do(h, "GET", loc, nil, withCookie(c)).Body.String()
		if !strings.Contains(body, "Sunrise instead") || strings.Contains(body, "#beach") || !strings.Contains(body, "#morning") {
			t.Errorf("update not applied: %s", body)
		}

		// htmx delete (the confirm dialog path) redirects via HX-Redirect.
		rec = do(h, "POST", loc+"/delete", nil, withCookie(c), htmx)
		if rec.Code != http.StatusNoContent || rec.Header().Get("HX-Redirect") != "/" {
			t.Errorf("htmx delete: code=%d hx=%q", rec.Code, rec.Header().Get("HX-Redirect"))
		}
		if rec = do(h, "GET", loc, nil, withCookie(c)); rec.Code != 404 {
			t.Errorf("deleted post still served: %d", rec.Code)
		}

		// Plain (no-JS) delete redirects normally, and a second delete is a 404.
		loc2 := createPost(t, h, c, "Another", "2026-11-19T10:00", "")
		if rec = do(h, "POST", loc2+"/delete", nil, withCookie(c)); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
			t.Errorf("plain delete: code=%d", rec.Code)
		}
		if rec = do(h, "POST", loc2+"/delete", nil, withCookie(c)); rec.Code != 404 {
			t.Errorf("double delete: %d", rec.Code)
		}
	})
}

func TestPostValidationAndNotFound(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)

	rec := do(h, "POST", "/new", postForm("   ", "2026-11-17T18:30", "x"), withCookie(c))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "caption or at least one photo") || !strings.Contains(rec.Body.String(), `value="Lisbon"`) {
		t.Errorf("blank caption: code=%d", rec.Code)
	}
	rec = do(h, "POST", "/new", postForm("hi", "not-a-date", ""), withCookie(c))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "valid date") {
		t.Errorf("bad date: code=%d", rec.Code)
	}

	for _, path := range []string{"/p/999", "/p/abc", "/p/0", "/p/-1", "/p/999/edit"} {
		if rec := do(h, "GET", path, nil, withCookie(c)); rec.Code != 404 {
			t.Errorf("GET %s: %d", path, rec.Code)
		}
	}
	if rec := do(h, "POST", "/p/999", postForm("x", "2026-11-17T18:30", ""), withCookie(c)); rec.Code != 404 {
		t.Errorf("update missing: %d", rec.Code)
	}
	if rec := do(h, "GET", "/?after=garbage", nil, withCookie(c)); rec.Code != http.StatusBadRequest {
		t.Errorf("bad cursor: %d", rec.Code)
	}
}

func TestCaptionsAreEscaped(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	createPost(t, h, c, `<script>alert(1)</script>`, "2026-11-17T18:30", "")
	body := do(h, "GET", "/", nil, withCookie(c)).Body.String()
	if strings.Contains(body, "<script>alert") || !strings.Contains(body, "&lt;script&gt;alert(1)") {
		t.Error("caption was not HTML-escaped")
	}
}

func TestFeedGroupsByMonthAndPaginates(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)

	// 12 November posts and 13 October posts: page one (20) ends mid-October, page two has the rest.
	for i := 0; i < 13; i++ {
		createPost(t, h, c, fmt.Sprintf("oct-%02d", i), fmt.Sprintf("2026-10-%02dT09:00", i+1), "")
	}
	for i := 0; i < 12; i++ {
		createPost(t, h, c, fmt.Sprintf("nov-%02d", i), fmt.Sprintf("2026-11-%02dT09:00", i+1), "")
	}

	card := regexp.MustCompile(`<article id="m\d+" class="card">`)
	page1 := do(h, "GET", "/", nil, withCookie(c)).Body.String()
	if n := len(card.FindAllString(page1, -1)); n != 20 {
		t.Fatalf("page 1 has %d cards, want 20", n)
	}
	if strings.Index(page1, "November 2026") > strings.Index(page1, "October 2026") || strings.Index(page1, "nov-11") > strings.Index(page1, "nov-10") {
		t.Error("page 1 not newest-first with month headings")
	}
	m := regexp.MustCompile(`hx-get="(/\?after=[^"]+)"`).FindStringSubmatch(page1)
	if m == nil {
		t.Fatal("page 1 has no infinite-scroll sentinel")
	}
	next := strings.ReplaceAll(m[1], "&amp;", "&")

	// The htmx request returns only the fragment: no layout, the remaining 5 cards, no sentinel,
	// and no repeated "October 2026" heading since page 1 already showed it.
	frag := do(h, "GET", next, nil, withCookie(c), htmx).Body.String()
	if strings.Contains(frag, "<html") || strings.Contains(frag, "hx-trigger") {
		t.Error("fragment should be bare and final")
	}
	if n := len(card.FindAllString(frag, -1)); n != 5 {
		t.Errorf("page 2 has %d cards, want 5", n)
	}
	if strings.Contains(frag, `<h2 class="month">`) || !strings.Contains(frag, "oct-00") {
		t.Error("month heading repeated across pages, or last post missing")
	}
}
