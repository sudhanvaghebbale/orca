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
		list, next, err := List(ctx, d, cursor, 2)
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
	if _, next, _ := List(ctx, d, nil, 5); next != nil {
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
	list, _, err := List(ctx, d, nil, 10)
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
