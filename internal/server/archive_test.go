package server

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func countTiles(html string) int { return strings.Count(html, `class="tile"`) }

func TestArchiveEmptyLibrary(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	code, body := get(t, h, c, "/archive")
	for _, want := range []string{"No memories yet.", `href="/new">Add your first one`, "<b>0</b><span>Memories</span>", `name="month" data-autosubmit`} {
		if !strings.Contains(body, want) {
			t.Errorf("empty archive lacks %q", want)
		}
	}
	if code != 200 || countTiles(body) != 0 || strings.Contains(body, "Since ") {
		t.Errorf("code=%d tiles=%d", code, countTiles(body))
	}
}

func TestArchiveGrid(t *testing.T) {
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)
	e.upload(t, c, "/new", url.Values{"caption": {"Pier"}, "location": {"Lisbon"}, "date": {"2026-11-17T18:00"}, "tags": {"beach"}},
		[]filePart{photoPart(t, "a.jpg", 50, 50), photoPart(t, "b.jpg", 50, 50)})
	e.upload(t, c, "/new", url.Values{"caption": {"Fog"}, "location": {"Serra"}, "date": {"2026-11-09T07:40"}}, []filePart{photoPart(t, "c.jpg", 50, 50)})
	createPost(t, e.h, c, "A note about the bakery on Rua Augusta, which is worth remembering for next time.", "2026-10-05T12:00", "food")

	_, body := get(t, e.h, c, "/archive")

	// Totals and the start date.
	for _, want := range []string{"<b>3</b><span>Memories</span>", "<b>3</b><span>Photos</span>", "<b>1</b><span>Year</span>", "Since October 2026"} {
		if !strings.Contains(body, want) {
			t.Errorf("archive lacks %q", want)
		}
	}
	// One tile per memory, grouped under month headings with counts, newest first.
	if n := countTiles(body); n != 3 {
		t.Errorf("%d tiles, want 3", n)
	}
	for _, want := range []string{`<h2 class="gmonth"><span>November 2026</span><small>2 memories</small></h2>`, `<h2 class="gmonth"><span>October 2026</span><small>1 memory</small></h2>`} {
		if !strings.Contains(body, want) {
			t.Errorf("archive lacks heading %q", want)
		}
	}
	// Photo tiles show the first photo; two photos get the "more than one" mark; a note shows its text.
	if !strings.Contains(body, `aria-label="Lisbon"`) || strings.Count(body, `<img src="/photos/`) < 2 || strings.Count(body, `class="ic i-layers"`) != 1 {
		t.Error("photo tiles wrong")
	}
	if !strings.Contains(body, `<span class="note-tile">A note about the bakery on Rua Augusta, which is worth remembering for next time.</span>`) &&
		!strings.Contains(body, `<span class="note-tile">A note about the bakery on Rua Augusta`) {
		t.Error("text-only memory has no note tile")
	}
	// The month picker lists the months with counts; the grid is the active view.
	for _, want := range []string{`<option value="2026-11">November 2026 (2)</option>`, `<option value="2026-10">October 2026 (1)</option>`,
		`<a href="/archive" aria-current="page" aria-label="Grid">`, `<a href="/" aria-label="Feed">`, `<a class="tab" href="/archive" aria-current="page"`} {
		if !strings.Contains(body, want) {
			t.Errorf("archive lacks %q", want)
		}
	}

	// Filters: month, and search (which keeps what was typed and the month list).
	_, nov := get(t, e.h, c, "/archive?month=2026-11")
	if countTiles(nov) != 2 || !strings.Contains(nov, `<option value="2026-11" selected>`) || strings.Contains(nov, "bakery") {
		t.Errorf("month filter: %d tiles", countTiles(nov))
	}
	_, q := get(t, e.h, c, "/archive?q=bakery")
	if countTiles(q) != 1 || !strings.Contains(q, `value="bakery"`) || !strings.Contains(q, `<option value="2026-10">October 2026 (1)</option>`) ||
		strings.Contains(q, `value="2026-11">`) {
		t.Errorf("search filter: %d tiles", countTiles(q))
	}
	_, none := get(t, e.h, c, "/archive?q=zebra")
	if countTiles(none) != 0 || !strings.Contains(none, "No memories match.") || !strings.Contains(none, `href="/archive">Show everything`) {
		t.Error("empty result wrong")
	}
	if code, _ := get(t, e.h, c, "/archive?month=nope"); code != 400 {
		t.Errorf("bad month: %d", code)
	}
	if code, _ := get(t, e.h, c, "/archive?after=nope"); code != 400 {
		t.Errorf("bad cursor: %d", code)
	}
	if rec := do(e.h, "GET", "/archive", nil); rec.Code != 303 || rec.Header().Get("Location") != "/login" {
		t.Errorf("unauthenticated: %d", rec.Code)
	}
}

func TestArchivePaginatesAndKeepsFilters(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	// 130 memories over four months: three pages of 60, 60 and 10.
	for i := 0; i < 130; i++ {
		month := 6 + i/35 // 35 per month: June..September
		day := 1 + i%28
		createPost(t, h, c, fmt.Sprintf("memory %03d", i), fmt.Sprintf("2026-%02d-%02dT%02d:00", month, day, i%24), "")
	}

	sentinel := regexp.MustCompile(`hx-get="([^"]+)"`)
	_, first := get(t, h, c, "/archive?q=memory")
	if n := countTiles(first); n != 60 {
		t.Fatalf("page 1 has %d tiles", n)
	}
	next := sentinel.FindStringSubmatch(first)
	if next == nil || !strings.Contains(next[1], "q=memory") || !strings.HasPrefix(next[1], "/archive?") {
		t.Fatalf("page 1 sentinel: %v", next)
	}

	total, headings := countTiles(first), strings.Count(first, `<h2 class="gmonth">`)
	for page := 2; next != nil; page++ {
		url := strings.ReplaceAll(next[1], "&amp;", "&")
		rec := do(h, "GET", url, nil, withCookie(c), htmx)
		frag := rec.Body.String()
		if strings.Contains(frag, "<html") {
			t.Fatal("fragment is a full page")
		}
		total += countTiles(frag)
		headings += strings.Count(frag, `<h2 class="gmonth">`)
		next = sentinel.FindStringSubmatch(frag)
		if page > 5 {
			t.Fatal("pagination does not end")
		}
	}
	if total != 130 {
		t.Errorf("saw %d tiles in total, want 130", total)
	}
	// A month that spans two pages gets its heading once, not again at the top of the next page.
	if headings != 4 {
		t.Errorf("%d month headings, want 4", headings)
	}
}
