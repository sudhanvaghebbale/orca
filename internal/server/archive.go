package server

import (
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/sudhanva/orca/internal/posts"
)

// archivePageSize is larger than the feed's: tiles are small, and a page of 60 fills a few screens.
const archivePageSize = 60

// tile is one square in the archive grid.
type tile struct {
	ID         int64
	Heading    string // month heading, set only on the first tile of each month
	MonthCount string
	Label      string // for the link's accessible name
	PhotoID    int64  // 0 for a memory with no photo
	File       string
	Multi      bool   // more than one photo
	Excerpt    string // caption shown on a photo-less tile
}

type archiveData struct {
	base
	Tiles      []tile
	Next       string
	Stats      posts.Stats
	Since      string
	Query      string
	Months     []monthOption
	Highlights []highlight
	Favorites  bool
	Chips      []chip
}

type monthOption struct {
	Value, Label string
	Selected     bool
}

func excerpt(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:max])) + "…"
}

func buildTiles(list []posts.Post, prevMonth string, counts map[string]int) []tile {
	tiles := make([]tile, 0, len(list))
	for _, p := range list {
		t := parseDate(p.Date)
		tl := tile{ID: p.ID, Label: p.Location, Multi: len(p.Photos) > 1}
		if tl.Label == "" {
			tl.Label = t.Format("2 January 2006")
		}
		if len(p.Photos) > 0 {
			tl.PhotoID, tl.File = p.Photos[0].ID, p.Photos[0].File
		} else {
			tl.Excerpt = excerpt(p.Caption, 90)
		}
		if month := p.Date[:7]; month != prevMonth {
			tl.Heading = t.Format("January 2006")
			if n := counts[month]; n > 0 {
				tl.MonthCount = plural(n, "memory", "memories")
			}
			prevMonth = month
		}
		tiles = append(tiles, tl)
	}
	return tiles
}

// handleArchive shows every memory as a grid of squares, newest first, grouped by month.
func (s *Server) handleArchive(w http.ResponseWriter, r *http.Request) {
	f, after, prevMonth, ok := feedParams(w, r, "")
	if !ok {
		return
	}
	ctx := r.Context()
	list, next, err := posts.List(ctx, s.db, f, after, archivePageSize)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	months, err := posts.Months(ctx, s.db, f) // ignores f.Month, so the picker lists every month
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	counts := make(map[string]int, len(months))
	for _, m := range months {
		counts[m.Month] = m.Count
	}

	data := archiveData{
		base:  base{Title: "Archive", Nav: "archive"},
		Tiles: buildTiles(list, prevMonth, counts),
		Query: f.Query, Favorites: f.Favorites,
	}
	if next != nil {
		data.Next = feedURL("/archive", f, next.String())
	}
	if after != nil && r.Header.Get("HX-Request") == "true" {
		s.r.fragment(w, http.StatusOK, "archive", "archive_page", data)
		return
	}

	for _, m := range months {
		data.Months = append(data.Months, monthOption{
			Value: m.Month, Label: fmt.Sprintf("%s (%d)", monthLabel(m.Month), m.Count), Selected: m.Month == f.Month,
		})
	}
	rail, err := s.buildRail(ctx, f.Month, 1)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	data.Stats = rail.Stats
	if len(rail.Stats.Since) >= 7 {
		data.Since = monthLabel(rail.Stats.Since[:7])
	}
	data.Highlights = highlights(rail, "", f.Favorites)
	if f.Favorites {
		g := f
		g.Favorites = false
		data.Chips = []chip{{Label: "Favourites", Clear: feedURL("/archive", g, "")}}
	}
	s.r.page(w, http.StatusOK, "archive", data)
}
