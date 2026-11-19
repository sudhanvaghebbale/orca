package server

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var cardCaptionRe = regexp.MustCompile(`<p class="caption">([^<]*)</p>`)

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
	if !strings.Contains(home, `<a href="/tag/golden-hour">#golden-hour</a>`) {
		t.Error("tags are not links")
	}

	// The month picker lists every month with counts; the current choice is selected.
	for _, want := range []string{"November 2026 (1)", "October 2026 (2)"} {
		if !strings.Contains(home, want) {
			t.Errorf("month picker lacks %q", want)
		}
	}
	_, october := get(t, h, c, "/?month=2026-10")
	if !strings.Contains(october, `value="2026-10" selected`) {
		t.Error("current month not selected")
	}

	// On a tag page the picker only counts that tag, the form keeps the tag, and there is a way out.
	_, tagPage := get(t, h, c, "/tag/beach")
	for _, want := range []string{`action="/tag/beach"`, "October 2026 (1)", "November 2026 (1)", "Tagged <strong>#beach</strong>", "Show all", "<title>#beach · Orca</title>"} {
		if !strings.Contains(tagPage, want) {
			t.Errorf("tag page lacks %q", want)
		}
	}
	if strings.Contains(tagPage, "(2)") {
		t.Error("tag page month counts include other posts")
	}

	// The search box keeps what was typed, and an empty result says so.
	_, search := get(t, h, c, "/?q=zebra")
	if !strings.Contains(search, `value="zebra"`) || !strings.Contains(search, "No memories match") || strings.Contains(search, "No memories yet") {
		t.Error("empty search result page wrong")
	}
	if !strings.Contains(search, "<title>Search · Orca</title>") {
		t.Error("search title missing")
	}

	// Query text is escaped, not interpreted.
	_, xss := get(t, h, c, "/?q="+url.QueryEscape(`"><script>alert(1)</script>`))
	if strings.Contains(xss, "<script>alert") {
		t.Error("search text was not escaped")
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
	for _, path := range []string{"/?q=x", "/tag/beach", "/?month=2026-10"} {
		rec := do(h, "GET", path, nil)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
			t.Errorf("GET %s unauthenticated: %d", path, rec.Code)
		}
	}
}
