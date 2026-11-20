package server

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/sudhanva/orca/internal/posts"
)

const (
	feedPageSize = 20
	// railMonths caps the month list in the desktop right-hand column; the Search page lists all.
	railMonths = 8
	// maxTags is how many tags the tag cloud and the circles at the top draw from.
	maxTags = 24
	// maxCircles is how many tags get a circle at the top of the feed (after "All").
	maxCircles = 12
)

func parseDate(date string) time.Time {
	t, _ := time.Parse(posts.DateLayout, date)
	return t
}

func monthLabel(month string) string { return parseDate(month + "-01T00:00").Format("January 2006") }

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// aspectClass picks the shape of a post's photo frame from its first photo, like most photo feeds:
// portrait 4:5, square, 4:3 or 16:9. Photos are cropped to fit, so a post keeps one steady frame.
func aspectClass(list []posts.Photo) string {
	if len(list) == 0 || list[0].Height == 0 {
		return "r-45"
	}
	switch r := float64(list[0].Width) / float64(list[0].Height); {
	case r < 0.9:
		return "r-45"
	case r < 1.15:
		return "r-11"
	case r < 1.6:
		return "r-43"
	default:
		return "r-169"
	}
}

type feedItem struct {
	posts.Post
	Heading    string // month heading, set only on the first post of each month
	MonthCount string // "6 memories", shown beside the heading
	DateLabel  string
	DateStamp  string
	Aspect     string
}

type chip struct{ Label, Clear string }

// highlight is one circle at the top of the feed: a tag, or "All".
type highlight struct {
	Label, URL, File string
	PhotoID          int64
	Heart            bool // shows a heart instead of a photo (the Favourites circle)
	Active           bool
}

type monthLink struct {
	Label, URL string
	Count      int
	Active     bool
}

// railData feeds the month and tag lists, which sit in the desktop right-hand column and make up
// the Search page on phones.
type railData struct {
	Stats  posts.Stats
	Months []monthLink
	Tags   []posts.TagCount
}

type feedData struct {
	base
	Items      []feedItem
	Next       string // URL of the next page (filters included), empty on the last page
	Chips      []chip
	Highlights []highlight
	Rail       railData
	Filtered   bool
}

// buildItems adds a month heading wherever the month changes. prevMonth is the month of the post
// just before this page ("" for the first page) so a heading isn't repeated across pages.
func buildItems(list []posts.Post, prevMonth string, counts map[string]int) []feedItem {
	items := make([]feedItem, 0, len(list))
	for _, p := range list {
		t := parseDate(p.Date)
		item := feedItem{
			Post: p, DateLabel: t.Format("2 Jan 2006"), DateStamp: t.Format("2 January 2006"), Aspect: aspectClass(p.Photos),
		}
		if month := p.Date[:7]; month != prevMonth {
			item.Heading = t.Format("January 2006")
			if n := counts[month]; n > 0 {
				item.MonthCount = plural(n, "memory", "memories")
			}
			prevMonth = month
		}
		items = append(items, item)
	}
	return items
}

// feedURL builds a feed address from a path and whichever filters are set. The tag is not a
// parameter: it is part of the path.
func feedURL(path string, f posts.Filter, after string) string {
	v := url.Values{}
	if f.Query != "" {
		v.Set("q", f.Query)
	}
	if f.Month != "" {
		v.Set("month", f.Month)
	}
	if f.Favorites {
		v.Set("fav", "1")
	}
	if after != "" {
		v.Set("after", after)
	}
	if len(v) == 0 {
		return path
	}
	return path + "?" + v.Encode()
}

// feedChips lists the active filters, each with the address that removes just that one.
func feedChips(path string, f posts.Filter, tag string) []chip {
	// without returns the address with one filter dropped and the others kept.
	without := func(to string, drop func(*posts.Filter)) string {
		g := f
		g.Tag = ""
		drop(&g)
		return feedURL(to, g, "")
	}
	var out []chip
	if tag != "" {
		out = append(out, chip{Label: "#" + tag, Clear: without("/", func(*posts.Filter) {})})
	}
	if f.Favorites {
		out = append(out, chip{Label: "Favourites", Clear: without(path, func(g *posts.Filter) { g.Favorites = false })})
	}
	if f.Query != "" {
		out = append(out, chip{Label: "“" + f.Query + "”", Clear: without(path, func(g *posts.Filter) { g.Query = "" })})
	}
	if f.Month != "" {
		out = append(out, chip{Label: monthLabel(f.Month), Clear: without(path, func(g *posts.Filter) { g.Month = "" })})
	}
	return out
}

func highlights(rail railData, tag string, favorites bool) []highlight {
	if len(rail.Tags) == 0 && rail.Stats.Favorites == 0 {
		return nil
	}
	out := []highlight{{Label: "All", URL: "/", File: rail.Stats.CoverFile, PhotoID: rail.Stats.CoverID, Active: tag == "" && !favorites}}
	if rail.Stats.Favorites > 0 {
		out = append(out, highlight{Label: "Favourites", URL: "/?fav=1", Heart: true, Active: tag == "" && favorites})
	}
	for i, t := range rail.Tags {
		if i == maxCircles {
			break
		}
		out = append(out, highlight{Label: t.Name, URL: "/tag/" + url.PathEscape(t.Name), File: t.CoverFile, PhotoID: t.CoverID, Active: t.Name == tag})
	}
	return out
}

// buildRail gathers the totals, months and tags. maxMonths <= 0 lists every month.
func (s *Server) buildRail(ctx context.Context, activeMonth string, maxMonths int) (railData, error) {
	var rail railData
	var err error
	if rail.Stats, err = posts.GetStats(ctx, s.db); err != nil {
		return rail, err
	}
	months, err := posts.Months(ctx, s.db, posts.Filter{})
	if err != nil {
		return rail, err
	}
	for i, m := range months {
		if maxMonths > 0 && i == maxMonths {
			break
		}
		rail.Months = append(rail.Months, monthLink{
			Label: monthLabel(m.Month), Count: m.Count, URL: feedURL("/", posts.Filter{Month: m.Month}, ""), Active: m.Month == activeMonth,
		})
	}
	rail.Tags, err = posts.Tags(ctx, s.db, maxTags)
	return rail, err
}

func (s *Server) handleFeed(w http.ResponseWriter, r *http.Request) { s.renderFeed(w, r, "") }

func (s *Server) handleTag(w http.ResponseWriter, r *http.Request) {
	s.renderFeed(w, r, strings.ToLower(r.PathValue("name")))
}

// renderFeed serves the feed, optionally narrowed by a tag (from the path) and by ?q= and ?month=.
// htmx follow-up requests (?after=) get just the next page of posts.
// feedParams reads the filters (?q=, ?month=) and the paging cursor (?after=) from a request. On a
// malformed value it answers 400 and reports false. prevMonth is the month of the post just before
// the page the cursor points to, so a month heading isn't repeated across pages.
func feedParams(w http.ResponseWriter, r *http.Request, tag string) (f posts.Filter, after *posts.Cursor, prevMonth string, ok bool) {
	q := r.URL.Query()
	f = posts.Filter{Query: strings.TrimSpace(q.Get("q")), Tag: tag, Favorites: q.Get("fav") == "1"}
	if m := q.Get("month"); m != "" {
		if !posts.ValidMonth(m) {
			http.Error(w, "Bad request", http.StatusBadRequest)
			return f, nil, "", false
		}
		f.Month = m
	}
	if v := q.Get("after"); v != "" {
		c, valid := posts.ParseCursor(v)
		if !valid {
			http.Error(w, "Bad request", http.StatusBadRequest)
			return f, nil, "", false
		}
		after, prevMonth = &c, c.Date[:7]
	}
	return f, after, prevMonth, true
}

// renderFeed serves the feed, optionally narrowed by a tag (from the path) and by ?q= and ?month=.
// htmx follow-up requests (?after=) get just the next page of posts.
func (s *Server) renderFeed(w http.ResponseWriter, r *http.Request, tag string) {
	f, after, prevMonth, ok := feedParams(w, r, tag)
	if !ok {
		return
	}

	ctx := r.Context()
	list, next, err := posts.List(ctx, s.db, f, after, feedPageSize)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// Month headings show how many memories the month has under the current filters.
	months, err := posts.Months(ctx, s.db, f)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	counts := make(map[string]int, len(months))
	for _, m := range months {
		counts[m.Month] = m.Count
	}

	path := "/"
	if tag != "" {
		path = "/tag/" + url.PathEscape(tag)
	}
	data := feedData{
		base:     base{Title: feedTitle(f, tag), Nav: "home"},
		Items:    buildItems(list, prevMonth, counts),
		Filtered: f.Query != "" || f.Tag != "" || f.Month != "" || f.Favorites,
	}
	if next != nil {
		data.Next = feedURL(path, f, next.String())
	}

	if after != nil && r.Header.Get("HX-Request") == "true" {
		s.r.fragment(w, http.StatusOK, "feed", "feed_page", data)
		return
	}

	if data.Rail, err = s.buildRail(ctx, f.Month, railMonths); err != nil {
		s.internalError(w, r, err)
		return
	}
	data.Highlights = highlights(data.Rail, tag, f.Favorites)
	data.Chips = feedChips(path, f, tag)
	s.r.page(w, http.StatusOK, "feed", data)
}

func feedTitle(f posts.Filter, tag string) string {
	switch {
	case tag != "":
		return "#" + tag
	case f.Query != "":
		return "Search"
	case f.Favorites:
		return "Favourites"
	}
	return ""
}

type searchData struct {
	base
	Rail railData
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	rail, err := s.buildRail(r.Context(), "", 0)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.r.page(w, http.StatusOK, "search", searchData{base: base{Title: "Search", Nav: "search"}, Rail: rail})
}

type accountData struct {
	base
	Stats    posts.Stats
	Username string
}

func (s *Server) handleAccount(w http.ResponseWriter, r *http.Request) {
	stats, err := posts.GetStats(r.Context(), s.db)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.r.page(w, http.StatusOK, "account", accountData{base: base{Title: "Account", Nav: "account"}, Stats: stats, Username: s.cfg.Username})
}

func (s *Server) handlePost(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadPost(w, r)
	if !ok {
		return
	}
	t := parseDate(p.Date)
	view := postView{
		Post: p, DateLong: t.Format("Monday, 2 January 2006 · 15:04"), DateShort: t.Format("2 Jan 2006, 15:04"), Aspect: aspectClass(p.Photos),
	}
	for i, ph := range p.Photos {
		if ph.HasOriginal {
			view.Originals = append(view.Originals, originalLink{Num: i + 1, ID: ph.ID, File: ph.File})
		}
	}
	s.r.page(w, http.StatusOK, "post", postData{base: base{Title: "Memory", Nav: "home", Back: "/"}, Post: view})
}
