package server

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

var captionRe = regexp.MustCompile(`<p class="caption">([^<]*)</p>`)

// captions lists the captions of the cards on a feed page, in order.
func captions(html string) []string {
	var out []string
	for _, m := range captionRe.FindAllStringSubmatch(html, -1) {
		out = append(out, m[1])
	}
	return out
}

func get(t *testing.T, h http.Handler, c *http.Cookie, path string, mutate ...func(*http.Request)) (int, string) {
	t.Helper()
	rec := do(h, "GET", path, nil, append([]func(*http.Request){withCookie(c)}, mutate...)...)
	return rec.Code, rec.Body.String()
}

func seedSearch(t *testing.T, h http.Handler, c *http.Cookie) {
	createPost(t, h, c, "Sunset at the pier", "2026-11-17T18:00", "beach golden-hour")
	createPost(t, h, c, "Coffee with Ana", "2026-10-05T09:00", "friends")
	createPost(t, h, c, "Beach cleanup", "2026-10-20T10:00", "beach volunteer")
}

func TestSearch(t *testing.T) {
	forBothAssetSources(t, func(t *testing.T, h http.Handler) {
		c := loginCookie(t, h)
		seedSearch(t, h, c)

		for name, tc := range map[string]struct {
			path string
			want []string
		}{
			"unfiltered":      {"/", []string{"Sunset at the pier", "Beach cleanup", "Coffee with Ana"}},
			"caption":         {"/?q=sunset", []string{"Sunset at the pier"}},
			"prefix":          {"/?q=sun", []string{"Sunset at the pier"}},
			"tag text":        {"/?q=volunteer", []string{"Beach cleanup"}},
			"caption and tag": {"/?q=beach", []string{"Sunset at the pier", "Beach cleanup"}},
			"hyphenated tag":  {"/?q=golden-hour", []string{"Sunset at the pier"}},
			"blank":           {"/?q=+", []string{"Sunset at the pier", "Beach cleanup", "Coffee with Ana"}},
			"no match":        {"/?q=zebra", nil},
			"fts syntax":      {`/?q=%22%28OR+*`, nil}, // sanitized to the plain word "or": no error, no match
		} {
			code, body := get(t, h, c, tc.path)
			if got := captions(body); code != 200 || strings.Join(got, "|") != strings.Join(tc.want, "|") {
				t.Errorf("%s: code=%d got %v, want %v", name, code, got, tc.want)
			}
		}

		// The search box keeps what was typed; with no match the page says so and offers a way out.
		_, body := get(t, h, c, "/?q=zebra")
		for _, want := range []string{`value="zebra"`, "No memories match.", "Show everything", "Results for “zebra”"} {
			if !strings.Contains(body, want) {
				t.Errorf("no-match page lacks %q", want)
			}
		}
		// A tag is a link that searches for it.
		_, body = get(t, h, c, "/")
		if !strings.Contains(body, `<a class="tag" href="/?q=golden-hour">#golden-hour</a>`) {
			t.Error("tags do not link to a search")
		}
	})
}

func TestFeedAndGridViews(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	seedSearch(t, h, c)

	// The feed is the default: cards with captions and hearts, and the header says so.
	_, feed := get(t, h, c, "/")
	for _, want := range []string{`class="items feed"`, `<article id="m`, `class="bar"`, `<a href="/" aria-label="Feed view" aria-current="page">`,
		`<a href="/?view=grid" aria-label="Grid view">`, `hx-get="/new" hx-target="#modal-body"`, `<dialog id="modal"`, `action="/logout"`,
		`<h2 class="month"><span>November 2026</span><small>1 memory</small></h2>`, `<small>2 memories</small>`} {
		if !strings.Contains(feed, want) {
			t.Errorf("feed lacks %q", want)
		}
	}

	// The grid shows tiles instead, and the view survives a search in the switch and the search box.
	_, grid := get(t, h, c, "/?view=grid&q=beach")
	for _, want := range []string{`class="items grid"`, `class="tile`, `<a href="/?q=beach" aria-label="Feed view">`,
		`<a href="/?q=beach&amp;view=grid" aria-label="Grid view" aria-current="page">`, `<input type="hidden" name="view" value="grid">`} {
		if !strings.Contains(grid, want) {
			t.Errorf("grid lacks %q", want)
		}
	}
	if strings.Contains(grid, `<article`) || strings.Count(grid, `class="tile`) != 2 {
		t.Errorf("grid should hold 2 tiles and no cards: %d tiles", strings.Count(grid, `class="tile`))
	}
}

func TestGridPaginationKeepsView(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	for i := 0; i < 50; i++ {
		createPost(t, h, c, fmt.Sprintf("memory %02d", i), fmt.Sprintf("2026-03-%02dT10:00", i%28+1), "")
	}
	_, first := get(t, h, c, "/?view=grid")
	m := regexp.MustCompile(`hx-get="(/\?after=[^"]+)"`).FindStringSubmatch(first)
	if n := strings.Count(first, `class="tile`); n != 48 || m == nil || !strings.Contains(m[1], "view=grid") {
		t.Fatalf("page 1: %d tiles, sentinel %v", n, m)
	}
	rest := do(h, "GET", strings.ReplaceAll(m[1], "&amp;", "&"), nil, withCookie(c), htmx).Body.String()
	if n := strings.Count(rest, `class="tile`); n != 2 || strings.Contains(rest, "<html") || strings.Contains(rest, "hx-trigger") {
		t.Errorf("page 2: %d tiles, fragment=%q", n, rest)
	}
}

// The grid is a plain run of tiles, newest first: no month headings, no dates, no large tiles.
func TestGridHasNoDatesOrHeadings(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	createPost(t, h, c, "older", "2026-09-01T10:00", "")
	createPost(t, h, c, "newer", "2026-10-01T10:00", "")
	_, grid := get(t, h, c, "/?view=grid")
	for _, bad := range []string{`class="month"`, "tile lead", "<small>", "October 2026", "1 October 2026"} {
		if strings.Contains(grid, bad) {
			t.Errorf("grid contains %q", bad)
		}
	}
	if strings.Count(grid, `class="tile"`) != 2 {
		t.Errorf("want 2 plain tiles")
	}
}

// Memories and the form open in a dialog on the main page: htmx asks for them and gets just the
// content, while a direct visit (or no JavaScript) still gets a whole page around the same content.
func TestDialogContentIsAFragmentForHTMX(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	loc := createPost(t, h, c, "Sunset", "2026-11-17T18:00", "beach")

	for _, path := range []string{"/new", loc, loc + "/edit"} {
		_, frag := get(t, h, c, path, htmx)
		_, page := get(t, h, c, path)
		if strings.Contains(frag, "<html") || strings.Contains(frag, `class="bar"`) {
			t.Errorf("htmx %s: got a whole page", path)
		}
		if !strings.Contains(page, `<html`) || !strings.Contains(page, `class="bar"`) || !strings.Contains(page, `<dialog id="modal"`) {
			t.Errorf("direct %s: not a whole page", path)
		}
		if !strings.Contains(frag, `data-close`) {
			t.Errorf("%s: nothing closes the dialog", path)
		}
	}
	_, memory := get(t, h, c, loc, htmx)
	for _, want := range []string{"Sunset", "Tuesday, 17 November 2026 · 18:00", `href="/?q=beach"`, `hx-get="` + loc + `/edit"`, `hx-confirm="Delete this memory?`} {
		if !strings.Contains(memory, want) {
			t.Errorf("memory dialog lacks %q", want)
		}
	}
}

func TestSavingReturnsToTheViewYouWereOn(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	from := func(ref string) func(*http.Request) { return func(r *http.Request) { r.Header.Set("Referer", ref) } }

	rec := do(h, "POST", "/new", postForm("one", "2026-11-17T18:00", ""), withCookie(c), from("http://example.com/?view=grid&q=beach"))
	if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/?view=grid&q=beach#m") {
		t.Errorf("created from the grid: %q", loc)
	}
	// A referer that is another page, or another site, falls back to the plain main page.
	for _, ref := range []string{"http://example.com/p/1/edit", "https://evil.example/?x=1", ""} {
		rec := do(h, "POST", "/new", postForm("two", "2026-11-17T18:00", ""), withCookie(c), from(ref))
		if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/#m") {
			t.Errorf("referer %q: %q", ref, loc)
		}
	}
}

func TestRetiredPagesAreGone(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	for _, path := range []string{"/archive", "/search", "/account", "/tag/beach"} {
		if code, _ := get(t, h, c, path); code != 404 {
			t.Errorf("GET %s: %d, want 404", path, code)
		}
	}
}

func TestSearchRequiresSession(t *testing.T) {
	h := newTestServer(t, false)
	if rec := do(h, "GET", "/?q=sunset", nil); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Errorf("signed out: %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestFeedURL(t *testing.T) {
	for _, tc := range []struct {
		q     string
		grid  bool
		after string
		want  string
	}{
		{"", false, "", "/"},
		{"", true, "", "/?view=grid"},
		{"a b", false, "", "/?q=a+b"},
		{"x", true, "2026-01-01T10:00~5", "/?after=2026-01-01T10%3A00~5&q=x&view=grid"},
	} {
		if got := feedURL(tc.q, tc.grid, tc.after); got != tc.want {
			t.Errorf("feedURL(%q, %v, %q) = %q, want %q", tc.q, tc.grid, tc.after, got, tc.want)
		}
	}
}
