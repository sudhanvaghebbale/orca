package posts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/sudhanva/orca/internal/db"
)

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "photos.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func mustCreate(t *testing.T, d *sql.DB, caption, date string, tags ...string) int64 {
	t.Helper()
	id, err := Create(context.Background(), d, Input{Caption: caption, Date: date, Tags: tags}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestParseTags(t *testing.T) {
	got := ParseTags("Road-Trip, #road-trip  beach\n#Beach ,, ")
	if want := []string{"road-trip", "beach"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := ParseTags("   "); got != nil {
		t.Errorf("blank input: %v", got)
	}
	if got := ParseTags(strings.Repeat("a", 100)); len(got[0]) != maxTagLen {
		t.Errorf("tag not truncated: %d", len(got[0]))
	}
	var b strings.Builder
	for i := 0; i < 50; i++ {
		fmt.Fprintf(&b, "tag%d ", i)
	}
	if got := ParseTags(b.String()); len(got) != maxTags {
		t.Errorf("tag count not capped: %d", len(got))
	}
}

func TestClean(t *testing.T) {
	in, err := Clean("  Hello  ", " Lisbon ", "2026-11-17T14:03:59", "#a b", false)
	if err != nil || in.Caption != "Hello" || in.Location != "Lisbon" || in.Date != "2026-11-17T14:03" || len(in.Tags) != 2 {
		t.Errorf("valid: %+v, %v", in, err)
	}
	for name, args := range map[string][4]string{
		"long caption":   {strings.Repeat("x", maxCaption+1), "", "2026-11-17T14:03", ""},
		"long location":  {"hi", strings.Repeat("x", maxLocation+1), "2026-11-17T14:03", ""},
		"missing date":   {"hi", "", "", ""},
		"malformed date": {"hi", "", "yesterday", ""},
	} {
		if _, err := Clean(args[0], args[1], args[2], args[3], false); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}

	// A blank caption is valid here (a post may be photos only); Create enforces "caption or photo".
	if _, err := Clean("   ", "", "2026-11-17T14:03", "", false); err != nil {
		t.Errorf("blank caption rejected: %v", err)
	}
	if in, err := Clean("hi", "", "", "", true); err != nil || in.Date != "" {
		t.Errorf("optional date: %+v, %v", in, err)
	}
}

func TestCreateGetUpdateDelete(t *testing.T) {
	ctx, d := context.Background(), testDB(t)
	id := mustCreate(t, d, "Beach day", "2026-07-01T10:00", "beach", "summer")

	p, err := Get(ctx, d, id)
	if err != nil || p.Caption != "Beach day" || !reflect.DeepEqual(p.Tags, []string{"beach", "summer"}) {
		t.Fatalf("get: %+v, %v", p, err)
	}

	// Update replaces tags, and a tag no post uses any more is removed.
	if _, err := Update(ctx, d, id, Input{Caption: "Beach night", Location: "Algarve", Date: "2026-07-01T21:00", Tags: []string{"beach", "night"}}, nil, nil); err != nil {
		t.Fatal(err)
	}
	p, _ = Get(ctx, d, id)
	if p.Caption != "Beach night" || p.Location != "Algarve" || p.Date != "2026-07-01T21:00" || !reflect.DeepEqual(p.Tags, []string{"beach", "night"}) {
		t.Errorf("after update: %+v", p)
	}
	var names string
	d.QueryRow(`SELECT group_concat(name) FROM (SELECT name FROM tags ORDER BY name)`).Scan(&names)
	if names != "beach,night" {
		t.Errorf("tags table = %q, want summer pruned", names)
	}

	if _, err := Delete(ctx, d, id); err != nil {
		t.Fatal(err)
	}
	if _, err := Get(ctx, d, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("get after delete: %v", err)
	}
	var n int
	d.QueryRow(`SELECT (SELECT COUNT(*) FROM tags) + (SELECT COUNT(*) FROM post_tags)`).Scan(&n)
	if n != 0 {
		t.Errorf("%d tag rows left after delete", n)
	}

	if _, err := Update(ctx, d, 999, Input{Caption: "x", Date: "2026-01-01T00:00"}, nil, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("update missing: %v", err)
	}
	if _, err := Delete(ctx, d, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete missing: %v", err)
	}
}

func TestSharedTagSurvivesOtherPostDeletion(t *testing.T) {
	ctx, d := context.Background(), testDB(t)
	a := mustCreate(t, d, "a", "2026-01-01T00:00", "shared")
	mustCreate(t, d, "b", "2026-01-02T00:00", "shared")
	if _, err := Delete(ctx, d, a); err != nil {
		t.Fatal(err)
	}
	var n int
	d.QueryRow(`SELECT COUNT(*) FROM tags WHERE name = 'shared'`).Scan(&n)
	if n != 1 {
		t.Errorf("shared tag was pruned while still in use")
	}
}

func TestListPagination(t *testing.T) {
	ctx, d := context.Background(), testDB(t)
	// Five posts, three of them in the same minute, to prove ties neither repeat nor vanish.
	var ids []int64
	for _, date := range []string{"2026-01-01T09:00", "2026-01-02T09:00", "2026-01-03T09:00", "2026-01-03T09:00", "2026-01-03T09:00"} {
		ids = append(ids, mustCreate(t, d, "p", date))
	}

	var seen []int64
	var cursor *Cursor
	for pages := 0; ; pages++ {
		if pages > 5 {
			t.Fatal("pagination did not terminate")
		}
		list, next, err := List(ctx, d, Filter{}, cursor, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range list {
			seen = append(seen, p.ID)
		}
		if next == nil {
			break
		}
		cursor = next
	}

	want := []int64{ids[4], ids[3], ids[2], ids[1], ids[0]} // date DESC, id DESC
	if !reflect.DeepEqual(seen, want) {
		t.Errorf("order = %v, want %v", seen, want)
	}

	// A page that exactly fills the limit must not report a phantom next page.
	if _, next, _ := List(ctx, d, Filter{}, nil, 5); next != nil {
		t.Errorf("unexpected next cursor: %+v", next)
	}
}

func TestCursorRoundTrip(t *testing.T) {
	c := Cursor{Date: "2026-11-17T14:03", ID: 42}
	got, ok := ParseCursor(c.String())
	if !ok || got != c {
		t.Errorf("got %+v ok=%v", got, ok)
	}
	for _, bad := range []string{"", "nope", "2026-11-17T14:03", "2026-11-17T14:03~x", "garbage~1", "'; DROP TABLE posts;--~1"} {
		if _, ok := ParseCursor(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}

func photo(file, takenAt string) NewPhoto {
	return NewPhoto{File: file, Width: 800, Height: 600, TakenAt: takenAt}
}

func TestPostsWithPhotos(t *testing.T) {
	ctx, d := context.Background(), testDB(t)
	lat, lon := 38.7, -9.1

	// A photos-only post: no caption, date taken from the first photo that has one.
	id, err := Create(ctx, d, Input{}, []NewPhoto{
		photo("a", ""),
		{File: "b", Width: 1, Height: 1, TakenAt: "2026-05-04T12:30", Lat: &lat, Lon: &lon, HasOriginal: true},
		photo("c", "2026-06-01T00:00"),
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err := Get(ctx, d, id)
	if err != nil || p.Date != "2026-05-04T12:30" || len(p.Photos) != 3 {
		t.Fatalf("get: %+v, %v", p, err)
	}
	if p.Photos[0].File != "a" || p.Photos[1].File != "b" || p.Photos[2].File != "c" {
		t.Errorf("photo order: %+v", p.Photos)
	}
	if p.Photos[0].TakenAt != "" || p.Photos[0].Lat != nil {
		t.Errorf("missing metadata should be empty: %+v", p.Photos[0])
	}
	b := p.Photos[1]
	if b.Lat == nil || *b.Lat != lat || *b.Lon != lon || !b.HasOriginal || b.TakenAt != "2026-05-04T12:30" {
		t.Errorf("metadata not round-tripped: %+v", b)
	}

	// The feed carries photos too, in one query for the whole page.
	other := mustCreate(t, d, "text only", "2026-01-01T00:00")
	list, _, err := List(ctx, d, Filter{}, nil, 10)
	if err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
	for _, q := range list {
		switch q.ID {
		case id:
			if len(q.Photos) != 3 {
				t.Errorf("feed photos = %d", len(q.Photos))
			}
		case other:
			if len(q.Photos) != 0 {
				t.Errorf("text post has photos: %+v", q.Photos)
			}
		}
	}

	ph, err := GetPhoto(ctx, d, b.ID)
	if err != nil || ph.File != "b" {
		t.Errorf("GetPhoto: %+v, %v", ph, err)
	}
	if _, err := GetPhoto(ctx, d, 9999); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetPhoto missing: %v", err)
	}

	// Delete reports the files to clean up, and the rows are gone.
	files, err := Delete(ctx, d, id)
	if err != nil || len(files) != 3 {
		t.Fatalf("delete: %v, %v", files, err)
	}
	var n int
	d.QueryRow(`SELECT COUNT(*) FROM photos`).Scan(&n)
	if n != 0 {
		t.Errorf("%d photo rows left", n)
	}
}

func TestEmptyPostsRejected(t *testing.T) {
	ctx, d := context.Background(), testDB(t)
	if _, err := Create(ctx, d, Input{Date: "2026-01-01T00:00"}, nil); !errors.Is(err, ErrEmptyPost) {
		t.Errorf("create: %v", err)
	}

	id, _ := Create(ctx, d, Input{Date: "2026-01-01T00:00"}, []NewPhoto{photo("only", "")})
	p, _ := Get(ctx, d, id)
	// Removing the last photo from a caption-less post would leave nothing, so it is refused...
	if _, err := Update(ctx, d, id, Input{Date: p.Date}, []int64{p.Photos[0].ID}, nil); !errors.Is(err, ErrEmptyPost) {
		t.Errorf("update to empty: %v", err)
	}
	if p, _ := Get(ctx, d, id); len(p.Photos) != 1 {
		t.Error("refused update still removed the photo")
	}
	// ...but swapping it for another photo, or adding a caption, is fine.
	removed, err := Update(ctx, d, id, Input{Date: p.Date}, []int64{p.Photos[0].ID}, []NewPhoto{photo("swap", "")})
	if err != nil || len(removed) != 1 || removed[0] != "only" {
		t.Errorf("swap: removed=%v err=%v", removed, err)
	}
}

func TestUpdateOnlyRemovesOwnPhotos(t *testing.T) {
	ctx, d := context.Background(), testDB(t)
	a, _ := Create(ctx, d, Input{Caption: "a", Date: "2026-01-01T00:00"}, []NewPhoto{photo("a1", "")})
	b, _ := Create(ctx, d, Input{Caption: "b", Date: "2026-01-02T00:00"}, []NewPhoto{photo("b1", "")})
	pb, _ := Get(ctx, d, b)

	// Asking to remove post b's photo while editing post a must not touch it.
	removed, err := Update(ctx, d, a, Input{Caption: "a", Date: "2026-01-01T00:00"}, []int64{pb.Photos[0].ID}, []NewPhoto{photo("a2", "")})
	if err != nil || len(removed) != 0 {
		t.Fatalf("removed=%v err=%v", removed, err)
	}
	if pb, _ := Get(ctx, d, b); len(pb.Photos) != 1 {
		t.Error("another post's photo was deleted")
	}
	pa, _ := Get(ctx, d, a)
	if len(pa.Photos) != 2 || pa.Photos[1].File != "a2" {
		t.Errorf("appended photo missing or misordered: %+v", pa.Photos)
	}
}

func TestMatchQuery(t *testing.T) {
	cases := map[string]string{
		"sunset":                  `"sunset"*`,
		"  sun   lis ":            `"sun"* "lis"*`,
		"road-trip":               `"road"* "trip"*`,
		`"foo" OR (bar*`:          `"foo"* "OR"* "bar"*`, // FTS syntax becomes plain words
		"café":                    `"café"*`,
		"":                        "",
		`"()*-:^`:                 "",
		"a b c d e f g h i j k l": `"a"* "b"* "c"* "d"* "e"* "f"* "g"* "h"* "i"* "j"*`,
	}
	for in, want := range cases {
		if got := matchQuery(in); got != want {
			t.Errorf("matchQuery(%q) = %q, want %q", in, got, want)
		}
	}
}

func ids(list []Post) []int64 {
	out := make([]int64, len(list))
	for i, p := range list {
		out[i] = p.ID
	}
	return out
}

func find(t *testing.T, d *sql.DB, f Filter) []int64 {
	t.Helper()
	list, _, err := List(context.Background(), d, f, nil, 50)
	if err != nil {
		t.Fatalf("List(%+v): %v", f, err)
	}
	return ids(list)
}

func TestSearchAndFilters(t *testing.T) {
	ctx, d := context.Background(), testDB(t)
	mk := func(caption, location, date string, tags ...string) int64 {
		id, err := Create(ctx, d, Input{Caption: caption, Location: location, Date: date, Tags: tags}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	a := mk("Sunset at the pier", "Lisbon", "2026-11-17T18:00", "beach", "golden-hour")
	b := mk("Coffee with Ana", "Porto", "2026-10-05T09:00", "friends")
	c := mk("Beach cleanup", "Faro", "2026-10-20T10:00", "beach", "volunteer")

	for name, tc := range map[string]struct {
		f    Filter
		want []int64
	}{
		"no filter":         {Filter{}, []int64{a, c, b}},
		"caption word":      {Filter{Query: "sunset"}, []int64{a}},
		"prefix":            {Filter{Query: "sun"}, []int64{a}},
		"case-insensitive":  {Filter{Query: "SUNSET"}, []int64{a}},
		"location":          {Filter{Query: "lisbon"}, []int64{a}},
		"tag via text":      {Filter{Query: "volunteer"}, []int64{c}},
		"hyphenated tag":    {Filter{Query: "golden-hour"}, []int64{a}},
		"caption and tag":   {Filter{Query: "beach"}, []int64{a, c}},
		"all words needed":  {Filter{Query: "beach cleanup"}, []int64{c}},
		"no match":          {Filter{Query: "zebra"}, nil},
		"blank query":       {Filter{Query: "  "}, []int64{a, c, b}},
		"punctuation only":  {Filter{Query: `"()`}, []int64{a, c, b}},
		"fts syntax":        {Filter{Query: `sun OR (`}, nil}, // "OR" is just another word here
		"tag":               {Filter{Tag: "beach"}, []int64{a, c}},
		"unknown tag":       {Filter{Tag: "nope"}, nil},
		"month":             {Filter{Month: "2026-10"}, []int64{c, b}},
		"empty month":       {Filter{Month: "2026-09"}, nil},
		"invalid month":     {Filter{Month: "2026-13"}, nil},
		"tag and month":     {Filter{Tag: "beach", Month: "2026-10"}, []int64{c}},
		"all three":         {Filter{Query: "cleanup", Tag: "beach", Month: "2026-10"}, []int64{c}},
		"december rollover": {Filter{Month: "2025-12"}, nil},
	} {
		if got := find(t, d, tc.f); !reflect.DeepEqual(got, tc.want) && !(len(got) == 0 && len(tc.want) == 0) {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}

	// The index follows edits: old words stop matching, new ones start.
	if _, err := Update(ctx, d, a, Input{Caption: "Sunrise at the pier", Location: "Cascais", Date: "2026-11-17T18:00", Tags: []string{"morning"}}, nil, nil); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string][]int64{"sunset": nil, "lisbon": nil, "golden": nil, "sunrise": {a}, "cascais": {a}, "morning": {a}} {
		if got := find(t, d, Filter{Query: q}); !reflect.DeepEqual(got, want) && !(len(got) == 0 && len(want) == 0) {
			t.Errorf("after update, %q: got %v, want %v", q, got, want)
		}
	}

	// ...and deletes.
	if _, err := Delete(ctx, d, c); err != nil {
		t.Fatal(err)
	}
	if got := find(t, d, Filter{Query: "cleanup"}); len(got) != 0 {
		t.Errorf("deleted post still searchable: %v", got)
	}
	var n int
	d.QueryRow(`SELECT COUNT(*) FROM posts_fts`).Scan(&n)
	if n != 2 {
		t.Errorf("fts rows = %d, want 2", n)
	}
}

func TestFilteredPagination(t *testing.T) {
	ctx, d := context.Background(), testDB(t)
	for i := 0; i < 5; i++ {
		mustCreate(t, d, "hit", fmt.Sprintf("2026-03-%02dT10:00", i+1), "bulk")
		mustCreate(t, d, "miss", fmt.Sprintf("2026-03-%02dT11:00", i+1), "other")
	}
	var seen int
	var cursor *Cursor
	for pages := 0; pages < 10; pages++ {
		list, next, err := List(ctx, d, Filter{Tag: "bulk"}, cursor, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range list {
			if p.Caption != "hit" {
				t.Fatalf("filter leaked %q", p.Caption)
			}
			seen++
		}
		if next == nil {
			break
		}
		cursor = next
	}
	if seen != 5 {
		t.Errorf("saw %d filtered posts across pages, want 5", seen)
	}
}

func TestMonths(t *testing.T) {
	ctx, d := context.Background(), testDB(t)
	mustCreate(t, d, "x", "2026-11-01T00:00", "beach")
	mustCreate(t, d, "x", "2026-10-02T00:00", "beach")
	mustCreate(t, d, "x", "2026-10-03T00:00")
	mustCreate(t, d, "x", "2025-12-31T23:59")

	got, err := Months(ctx, d, Filter{})
	want := []MonthCount{{"2026-11", 1}, {"2026-10", 2}, {"2025-12", 1}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("all: %v, %v", got, err)
	}
	// Narrowed by tag, and its own month filter is ignored.
	got, _ = Months(ctx, d, Filter{Tag: "beach", Month: "2026-11"})
	if want := []MonthCount{{"2026-11", 1}, {"2026-10", 1}}; !reflect.DeepEqual(got, want) {
		t.Errorf("tag: %v", got)
	}
}

func TestValidMonth(t *testing.T) {
	for in, want := range map[string]bool{"2026-11": true, "2026-1": false, "2026-13": false, "": false, "2026-11-01": false, "abcd-ef": false} {
		if ValidMonth(in) != want {
			t.Errorf("ValidMonth(%q) = %v", in, !want)
		}
	}
}

func TestSourceHashMarksImportedPhotos(t *testing.T) {
	ctx, d := context.Background(), testDB(t)
	if ok, err := PhotoImported(ctx, d, "abc"); err != nil || ok {
		t.Fatalf("before: %v, %v", ok, err)
	}
	// Uploads have no hash; several of them must not collide on the UNIQUE column.
	for i := 0; i < 2; i++ {
		if _, err := Create(ctx, d, Input{Caption: "u", Date: "2026-01-01T00:00"}, []NewPhoto{photo(fmt.Sprintf("u%d", i), "")}); err != nil {
			t.Fatalf("upload without hash: %v", err)
		}
	}
	np := photo("h", "")
	np.SourceHash = "abc"
	if _, err := Create(ctx, d, Input{Date: "2026-01-01T00:00"}, []NewPhoto{np}); err != nil {
		t.Fatal(err)
	}
	if ok, err := PhotoImported(ctx, d, "abc"); err != nil || !ok {
		t.Errorf("after: %v, %v", ok, err)
	}
	// The same hash twice is rejected by the database, and the failed post leaves nothing behind.
	np.File = "h2"
	if _, err := Create(ctx, d, Input{Date: "2026-01-02T00:00"}, []NewPhoto{np}); err == nil {
		t.Error("duplicate source hash accepted")
	}
	var n int
	d.QueryRow(`SELECT COUNT(*) FROM posts`).Scan(&n)
	if n != 3 {
		t.Errorf("%d posts, want 3 (failed create must roll back)", n)
	}
}

func TestStatsAndTags(t *testing.T) {
	ctx, d := context.Background(), testDB(t)

	empty, err := GetStats(ctx, d)
	if err != nil || empty != (Stats{}) {
		t.Fatalf("empty stats: %+v, %v", empty, err)
	}
	if tags, err := Tags(ctx, d, 0); err != nil || len(tags) != 0 {
		t.Fatalf("empty tags: %v, %v", tags, err)
	}

	mk := func(date string, tags []string, files ...string) {
		var add []NewPhoto
		for _, f := range files {
			add = append(add, photo(f, ""))
		}
		if _, err := Create(ctx, d, Input{Caption: "x", Date: date, Tags: tags}, add); err != nil {
			t.Fatal(err)
		}
	}
	mk("2025-03-01T10:00", []string{"beach"}, "old1", "old2")
	mk("2026-06-01T10:00", []string{"beach", "trip"}, "mid")
	mk("2026-07-01T10:00", []string{"beach"}) // newest, but has no photo
	mk("2026-08-01T10:00", []string{"food"}, "new1", "new2")

	s, err := GetStats(ctx, d)
	if err != nil || s.Memories != 4 || s.Photos != 5 || s.Years != 2 || s.CoverFile != "new1" || s.CoverID == 0 {
		t.Errorf("stats: %+v, %v", s, err)
	}

	tags, err := Tags(ctx, d, 0)
	if err != nil || len(tags) != 3 {
		t.Fatalf("tags: %v, %v", tags, err)
	}
	// Busiest first, ties by name.
	if tags[0].Name != "beach" || tags[0].Count != 3 || tags[1].Name != "food" || tags[2].Name != "trip" {
		t.Errorf("order: %+v", tags)
	}
	// A tag's cover is the newest photo among its memories: "beach" skips the newer photo-less memory.
	if tags[0].CoverFile != "mid" || tags[1].CoverFile != "new1" || tags[2].CoverFile != "mid" {
		t.Errorf("covers: %+v", tags)
	}

	if limited, _ := Tags(ctx, d, 2); len(limited) != 2 {
		t.Errorf("limit ignored: %v", limited)
	}

	// A tag whose memories have no photos has no cover.
	mk("2026-09-01T10:00", []string{"words", "words2"})
	all, _ := Tags(ctx, d, 0)
	for _, tc := range all {
		if tc.Name == "words" && (tc.CoverID != 0 || tc.CoverFile != "") {
			t.Errorf("photo-less tag has a cover: %+v", tc)
		}
	}
}

func TestFavorites(t *testing.T) {
	ctx, d := context.Background(), testDB(t)
	a := mustCreate(t, d, "first", "2026-01-01T00:00", "x")
	b := mustCreate(t, d, "second", "2026-01-02T00:00")
	c := mustCreate(t, d, "third", "2026-01-03T00:00", "x")

	if p, _ := Get(ctx, d, a); p.Favorite {
		t.Fatal("new memories must not start as favourites")
	}
	var before string
	d.QueryRow(`SELECT updated_at FROM posts WHERE id = ?`, a).Scan(&before)

	for _, id := range []int64{a, c} {
		if err := SetFavorite(ctx, d, id, true); err != nil {
			t.Fatal(err)
		}
	}
	if p, _ := Get(ctx, d, a); !p.Favorite || p.Caption != "first" || len(p.Tags) != 1 {
		t.Errorf("after favouriting: %+v", p)
	}
	var after string
	d.QueryRow(`SELECT updated_at FROM posts WHERE id = ?`, a).Scan(&after)
	if after != before {
		t.Error("favouriting changed updated_at")
	}

	// The list carries the flag, and the filter keeps only favourites (and combines with others).
	if got := find(t, d, Filter{Favorites: true}); !reflect.DeepEqual(got, []int64{c, a}) {
		t.Errorf("favourites: %v", got)
	}
	if got := find(t, d, Filter{}); !reflect.DeepEqual(got, []int64{c, b, a}) {
		t.Errorf("unfiltered: %v", got)
	}
	if got := find(t, d, Filter{Favorites: true, Query: "third"}); !reflect.DeepEqual(got, []int64{c}) {
		t.Errorf("favourites and search: %v", got)
	}
	if got := find(t, d, Filter{Favorites: true, Month: "2026-02"}); len(got) != 0 {
		t.Errorf("favourites and month: %v", got)
	}
	list, _, _ := List(ctx, d, Filter{}, nil, 10)
	if !list[0].Favorite || list[1].Favorite || !list[2].Favorite {
		t.Errorf("flags in list: %v %v %v", list[0].Favorite, list[1].Favorite, list[2].Favorite)
	}

	if s, _ := GetStats(ctx, d); s.Favorites != 2 {
		t.Errorf("stats favourites = %d", s.Favorites)
	}
	if months, _ := Months(ctx, d, Filter{Favorites: true}); len(months) != 1 || months[0].Count != 2 {
		t.Errorf("months under favourites: %v", months)
	}

	// Turning it off, idempotence, and a missing memory.
	if err := SetFavorite(ctx, d, a, false); err != nil {
		t.Fatal(err)
	}
	if err := SetFavorite(ctx, d, a, false); err != nil {
		t.Errorf("repeating an unfavourite should be fine: %v", err)
	}
	if got := find(t, d, Filter{Favorites: true}); !reflect.DeepEqual(got, []int64{c}) {
		t.Errorf("after unfavouriting: %v", got)
	}
	if err := SetFavorite(ctx, d, 999, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing memory: %v", err)
	}

	// Editing a memory keeps its flag.
	if _, err := Update(ctx, d, c, Input{Caption: "third, edited", Date: "2026-01-03T00:00"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if p, _ := Get(ctx, d, c); !p.Favorite {
		t.Error("editing cleared the favourite flag")
	}
}
