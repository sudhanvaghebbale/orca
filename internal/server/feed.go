package server

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sudhanva/orca/internal/posts"
)

const (
	feedPageSize = 20
	gridPageSize = 48
	// leadMin is how many memories a month needs before its first tile is drawn large in the grid.
	leadMin = 5
)

func parseDate(date string) time.Time {
	t, _ := time.Parse(posts.DateLayout, date)
	return t
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func excerpt(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:max])) + "…"
}

// feedURL is the address of the page for a search, a view and a paging cursor. The templates use it
// too, so the search box, the view switch and infinite scroll always agree.
func feedURL(q string, grid bool, after string) string {
	v := url.Values{}
	if q != "" {
		v.Set("q", q)
	}
	if grid {
		v.Set("view", "grid")
	}
	if after != "" {
		v.Set("after", after)
	}
	if len(v) == 0 {
		return "/"
	}
	return "/?" + v.Encode()
}

type feedItem struct {
	posts.Post
	Title      string // the place, or the date when there is none
	DateLabel  string
	Excerpt    string // caption shown on a tile without a photo
	Heading    string // month heading, set only on the first memory of each month
	MonthCount string
	Lead       bool // draw this tile large (first of a busy month)
}

type feedData struct {
	base
	Items []feedItem
	Next  string // URL of the next page, empty on the last one
}

// buildItems adds a month heading wherever the month changes. prevMonth is the month of the memory
// just before this page ("" for the first page) so a heading isn't repeated across pages.
func buildItems(list []posts.Post, prevMonth string, counts map[string]int) []feedItem {
	items := make([]feedItem, 0, len(list))
	for _, p := range list {
		t := parseDate(p.Date)
		it := feedItem{Post: p, Title: p.Location, DateLabel: t.Format("2 January 2006"), Excerpt: excerpt(p.Caption, 100)}
		if it.Title == "" {
			it.Title = it.DateLabel
		}
		if month := p.Date[:7]; month != prevMonth {
			n := counts[month]
			it.Heading, it.MonthCount, it.Lead = t.Format("January 2006"), plural(n, "memory", "memories"), n >= leadMin
			prevMonth = month
		}
		items = append(items, it)
	}
	return items
}

// handleFeed is the app's one page: every memory, newest first, as a feed or a grid (?view=grid),
// optionally narrowed by ?q=. htmx follow-up requests (?after=) get just the next page.
func (s *Server) handleFeed(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f, grid := posts.Filter{Query: strings.TrimSpace(q.Get("q"))}, q.Get("view") == "grid"

	var after *posts.Cursor
	var prevMonth string
	if v := q.Get("after"); v != "" {
		c, ok := posts.ParseCursor(v)
		if !ok {
			http.Error(w, "Bad request", http.StatusBadRequest)
			return
		}
		after, prevMonth = &c, c.Date[:7]
	}

	size := feedPageSize
	if grid {
		size = gridPageSize
	}
	list, next, err := posts.List(r.Context(), s.db, f, after, size)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	months, err := posts.Months(r.Context(), s.db, f) // memories per month, for the headings
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	counts := make(map[string]int, len(months))
	for _, m := range months {
		counts[m.Month] = m.Count
	}

	data := feedData{base: base{App: true, Query: f.Query, Grid: grid}, Items: buildItems(list, prevMonth, counts)}
	if next != nil {
		data.Next = feedURL(f.Query, grid, next.String())
	}
	if after != nil && r.Header.Get("HX-Request") == "true" {
		s.r.fragment(w, http.StatusOK, "feed", "page", data)
		return
	}
	s.r.page(w, http.StatusOK, "feed", data)
}

func (s *Server) handlePost(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadPost(w, r)
	if !ok {
		return
	}
	t := parseDate(p.Date)
	view := postView{Post: p, Title: p.Location, DateLong: t.Format("Monday, 2 January 2006 · 15:04")}
	if view.Title == "" {
		view.Title = "Memory"
	}
	for i, ph := range p.Photos {
		if ph.HasOriginal {
			view.Originals = append(view.Originals, originalLink{Num: i + 1, ID: ph.ID, File: ph.File})
		}
	}
	s.r.show(w, r, http.StatusOK, "post", postData{base: base{Title: "Memory", App: true}, Post: view})
}
