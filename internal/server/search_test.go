package server

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var cardCaptionRe = regexp.MustCompile(`<span class="text">([^<]*)</span>`)

// captions lists the captions of the cards on a page, in order.
func captions(html string) []string {
	var out []string
	for _, m := range cardCaptionRe.FindAllStringSubmatch(html, -1) {
		out = append(out, m[1])
	}
	return out
}

func get(t *testing.T, h http.Handler, c *http.Cookie, path string) (int, string) {
	t.Helper()
	rec := do(h, "GET", path, nil, withCookie(c))
	return rec.Code, rec.Body.String()
}

func seedSearch(t *testing.T, h http.Handler, c *http.Cookie) {
	createPost(t, h, c, "Sunset at the pier", "2026-11-17T18:00", "beach golden-hour")
	createPost(t, h, c, "Coffee with Ana", "2026-10-05T09:00", "friends")
	createPost(t, h, c, "Beach cleanup", "2026-10-20T10:00", "beach volunteer")
}

func TestSearchTagAndMonthFilters(t *testing.T) {
	forBothAssetSources(t, func(t *testing.T, h http.Handler) {
		c := loginCookie(t, h)
		seedSearch(t, h, c)

		for name, tc := range map[string]struct {
			path string
			want []string
		}{
			"unfiltered":       {"/", []string{"Sunset at the pier", "Beach cleanup", "Coffee with Ana"}},
			"search caption":   {"/?q=sunset", []string{"Sunset at the pier"}},
			"search prefix":    {"/?q=sun", []string{"Sunset at the pier"}},
			"search location":  {"/?q=lisbon", []string{"Sunset at the pier", "Beach cleanup", "Coffee with Ana"}}, // postForm gives every post "Lisbon"
			"search tag text":  {"/?q=volunteer", []string{"Beach cleanup"}},
			"search both":      {"/?q=beach", []string{"Sunset at the pier", "Beach cleanup"}},
			"tag page":         {"/tag/beach", []string{"Sunset at the pier", "Beach cleanup"}},
			"tag page, case":   {"/tag/Beach", []string{"Sunset at the pier", "Beach cleanup"}},
			"unknown tag":      {"/tag/nope", nil},
			"month":            {"/?month=2026-10", []string{"Beach cleanup", "Coffee with Ana"}},
			"tag and month":    {"/tag/beach?month=2026-10", []string{"Beach cleanup"}},
			"search and month": {"/?q=coffee&month=2026-10", []string{"Coffee with Ana"}},
			"blank search":     {"/?q=+", []string{"Sunset at the pier", "Beach cleanup", "Coffee with Ana"}},
			"fts syntax":       {`/?q=%22%28OR+*`, nil}, // sanitized to the plain word "or": no error, no match
		} {
			code, body := get(t, h, c, tc.path)
			got := captions(body)
			if code != 200 || strings.Join(got, "|") != strings.Join(tc.want, "|") {
				t.Errorf("%s (%s): code=%d got %v, want %v", name, tc.path, code, got, tc.want)
			}
		}

		for _, path := range []string{"/?month=2026-13", "/?month=nov", "/tag/beach?month=2026-1"} {
			if code, _ := get(t, h, c, path); code != http.StatusBadRequest {
				t.Errorf("GET %s: code=%d, want 400", path, code)
			}
		}
	})
}

func TestFilterUI(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	seedSearch(t, h, c)

	// Tags are links to their pages.
	_, home := get(t, h, c, "/")
	if !strings.Contains(home, `<a class="tag" href="/tag/golden-hour">#golden-hour</a>`) {
		t.Error("tags are not links")
	}

	// Month headings carry a count, and the right-hand column lists every month with its total.
	for _, want := range []string{"<small>1 memory</small>", "<small>2 memories</small>",
		`<a href="/?month=2026-11">November 2026<small>1</small></a>`, `<a href="/?month=2026-10">October 2026<small>2</small></a>`} {
		if !strings.Contains(home, want) {
			t.Errorf("home lacks %q", want)
		}
	}
	_, october := get(t, h, c, "/?month=2026-10")
	if !strings.Contains(october, `<a href="/?month=2026-10" aria-current="page">`) || !strings.Contains(october, "Remove filter October 2026") {
		t.Error("current month not marked")
	}

	// On a tag page the filter shows as a removable chip, the tag's circle is active, and the title says so.
	_, tagPage := get(t, h, c, "/tag/beach")
	for _, want := range []string{`aria-label="Remove filter #beach"`, `class="chip-link" href="/"`,
		`<a class="hl" href="/tag/beach" aria-current="page">`, "<title>#beach · Orca</title>"} {
		if !strings.Contains(tagPage, want) {
			t.Errorf("tag page lacks %q", want)
		}
	}
	if strings.Contains(tagPage, `<a class="hl" href="/" aria-current="page">`) {
		t.Error("the All circle is active on a tag page")
	}

	// The chip removes only its own filter.
	_, both := get(t, h, c, "/tag/beach?month=2026-10&q=cleanup")
	for _, want := range []string{`href="/?month=2026-10&amp;q=cleanup"`, `href="/tag/beach?month=2026-10"`, `href="/tag/beach?q=cleanup"`} {
		if !strings.Contains(both, want) {
			t.Errorf("combined filters lack a chip link %q", want)
		}
	}

	// An empty result says so, keeps what was typed in a chip, and offers the way out.
	_, search := get(t, h, c, "/?q=zebra")
	if !strings.Contains(search, "No memories match.") || strings.Contains(search, "No memories yet") || !strings.Contains(search, "“zebra”") ||
		!strings.Contains(search, "<title>Search · Orca</title>") {
		t.Error("empty search result page wrong")
	}

	// Query text is escaped, not interpreted.
	_, xss := get(t, h, c, "/?q="+url.QueryEscape(`"><script>alert(1)</script>`))
	if strings.Contains(xss, "<script>alert") {
		t.Error("search text was not escaped")
	}
}

func TestSearchAndAccountPages(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)

	// Even with nothing in the library the pages render.
	if code, body := get(t, h, c, "/search"); code != 200 || !strings.Contains(body, `role="search"`) || !strings.Contains(body, `name="q"`) {
		t.Errorf("empty /search: code=%d", code)
	}

	seedSearch(t, h, c)
	_, body := get(t, h, c, "/search")
	for _, want := range []string{`action="/"`, `<a href="/?month=2026-10">October 2026<small>2</small></a>`, `<a href="/tag/beach">#beach</a>`, `<a href="/tag/volunteer">#volunteer</a>`} {
		if !strings.Contains(body, want) {
			t.Errorf("/search lacks %q", want)
		}
	}
	if !strings.Contains(body, `href="/search" aria-current="page"`) {
		t.Error("Search tab not marked active")
	}

	code, account := get(t, h, c, "/account")
	for _, want := range []string{"<b>3</b><span>Memories</span>", "<b>0</b><span>Photos</span>", "<b>1</b><span>Year</span>",
		"<strong>me</strong>", `action="/logout"`, `href="/account" aria-current="page"`} {
		if !strings.Contains(account, want) {
			t.Errorf("/account lacks %q", want)
		}
	}
	if code != 200 {
		t.Errorf("/account: %d", code)
	}
}

func TestAppShellAndTabs(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)

	for path, active := range map[string]string{"/": "/", "/search": "/search", "/new": "/new", "/archive": "/archive", "/account": "/account", "/tag/x": "/"} {
		_, body := get(t, h, c, path)
		for _, want := range []string{`class="tabbar"`, `class="side"`, `<a class="wordmark" href="/">Orca</a>`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s lacks %q", path, want)
			}
		}
		want := 2 // once in the tab bar, once in the side column
		if path == "/archive" {
			want = 3 // and the Grid/Feed switch
		}
		if n := strings.Count(body, `aria-current="page"`); n != want {
			t.Errorf("%s marks %d items active, want %d", path, n, want)
		}
		if !strings.Contains(body, `<a class="tab" href="`+active+`" aria-current="page"`) {
			t.Errorf("%s: tab %s not active", path, active)
		}
	}

	// The sign-in page has no app chrome.
	_, login := get(t, h, c, "/login")
	_ = login
	if body := do(h, "GET", "/login", nil).Body.String(); strings.Contains(body, `class="tabbar"`) || strings.Contains(body, `class="side"`) {
		t.Error("sign-in page shows the app chrome")
	}
}

func TestHighlightCircles(t *testing.T) {
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)
	e.upload(t, c, "/new", url.Values{"caption": {"one"}, "tags": {"beach"}, "date": {"2026-05-01T10:00"}}, []filePart{photoPart(t, "a.jpg", 60, 60)})
	e.upload(t, c, "/new", url.Values{"caption": {"two"}, "tags": {"words"}, "date": {"2026-06-01T10:00"}}, nil)

	_, home := get(t, e.h, c, "/")
	if !strings.Contains(home, `<nav class="hls" aria-label="Tags">`) {
		t.Fatal("no circles")
	}
	// "All" comes first and is active; tags with a photo show it, tags without one show a glyph.
	all := strings.Index(home, `<a class="hl" href="/" aria-current="page">`)
	beach := strings.Index(home, `href="/tag/beach"`)
	words := strings.Index(home, `href="/tag/words"`)
	if all < 0 || beach < all || words < beach {
		t.Errorf("circle order: all=%d beach=%d words=%d", all, beach, words)
	}
	circle := home[beach : strings.Index(home[beach:], "</a>")+beach]
	if !strings.Contains(circle, `<img src="/photos/`) {
		t.Errorf("beach circle has no photo: %s", circle)
	}
	circle = home[words : strings.Index(home[words:], "</a>")+words]
	if strings.Contains(circle, "<img") || !strings.Contains(circle, `class="glyph"`) {
		t.Errorf("photo-less tag should show a glyph: %s", circle)
	}

	// Without any tags there is no row at all.
	empty := newTestServer(t, false)
	ec := loginCookie(t, empty)
	if _, body := get(t, empty, ec, "/"); strings.Contains(body, `class="hls"`) || !strings.Contains(body, "No memories yet.") {
		t.Error("empty library page wrong")
	}
}

func TestInfiniteScrollKeepsFilters(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	for i := 0; i < 25; i++ {
		createPost(t, h, c, fmt.Sprintf("bulk-%02d", i), fmt.Sprintf("2026-03-%02dT10:00", i+1), "bulk")
		createPost(t, h, c, fmt.Sprintf("other-%02d", i), fmt.Sprintf("2026-03-%02dT11:00", i+1), "other")
	}

	for _, start := range []string{"/tag/bulk", "/?q=bulk&month=2026-03", "/tag/bulk?q=bulk"} {
		_, first := get(t, h, c, start)
		if n := len(captions(first)); n != 20 {
			t.Fatalf("%s: first page has %d cards", start, n)
		}
		m := regexp.MustCompile(`hx-get="([^"]+)"`).FindStringSubmatch(first)
		if m == nil {
			t.Fatalf("%s: no sentinel", start)
		}
		next := strings.ReplaceAll(m[1], "&amp;", "&")
		if !strings.Contains(next, "after=") || (strings.HasPrefix(start, "/tag/") && !strings.HasPrefix(next, "/tag/bulk?")) {
			t.Errorf("%s: sentinel %q lost the filter", start, next)
		}

		rec := do(h, "GET", next, nil, withCookie(c), htmx)
		rest := captions(rec.Body.String())
		if len(rest) != 5 || strings.Contains(rec.Body.String(), "other-") || strings.Contains(rec.Body.String(), "hx-trigger") {
			t.Errorf("%s: second page has %d cards (%v)", start, len(rest), rest)
		}
		for _, cap := range append(captions(first), rest...) {
			if !strings.HasPrefix(cap, "bulk-") {
				t.Errorf("%s: filter leaked %q", start, cap)
			}
		}
	}
}

func TestSearchFollowsEditsAndDeletes(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	loc := createPost(t, h, c, "Picnic in the park", "2026-05-01T12:00", "outdoors")

	if _, body := get(t, h, c, "/?q=picnic"); len(captions(body)) != 1 {
		t.Fatal("new post not searchable")
	}
	do(h, "POST", loc, postForm("Dinner downtown", "2026-05-01T12:00", "city"), withCookie(c))
	for q, want := range map[string]int{"picnic": 0, "outdoors": 0, "dinner": 1, "city": 1} {
		if _, body := get(t, h, c, "/?q="+q); len(captions(body)) != want {
			t.Errorf("after edit, q=%s: %d results, want %d", q, len(captions(body)), want)
		}
	}
	do(h, "POST", loc+"/delete", nil, withCookie(c))
	if _, body := get(t, h, c, "/?q=dinner"); len(captions(body)) != 0 {
		t.Error("deleted post still searchable")
	}
}

func TestSearchRequiresSession(t *testing.T) {
	h := newTestServer(t, false)
	for _, path := range []string{"/?q=x", "/tag/beach", "/?month=2026-10", "/search", "/account"} {
		rec := do(h, "GET", path, nil)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
			t.Errorf("GET %s unauthenticated: %d", path, rec.Code)
		}
	}
}
