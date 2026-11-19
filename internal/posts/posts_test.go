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
	id, err := Create(context.Background(), d, Input{Caption: caption, Date: date, Tags: tags})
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
	in, err := Clean("  Hello  ", " Lisbon ", "2026-11-17T14:03:59", "#a b")
	if err != nil || in.Caption != "Hello" || in.Location != "Lisbon" || in.Date != "2026-11-17T14:03" || len(in.Tags) != 2 {
		t.Errorf("valid: %+v, %v", in, err)
	}
	for name, args := range map[string][4]string{
		"empty caption":  {"   ", "", "2026-11-17T14:03", ""},
		"long caption":   {strings.Repeat("x", maxCaption+1), "", "2026-11-17T14:03", ""},
		"long location":  {"hi", strings.Repeat("x", maxLocation+1), "2026-11-17T14:03", ""},
		"missing date":   {"hi", "", "", ""},
		"malformed date": {"hi", "", "yesterday", ""},
	} {
		if _, err := Clean(args[0], args[1], args[2], args[3]); err == nil {
			t.Errorf("%s: expected error", name)
		}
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
	if err := Update(ctx, d, id, Input{Caption: "Beach night", Location: "Algarve", Date: "2026-07-01T21:00", Tags: []string{"beach", "night"}}); err != nil {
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

	if err := Delete(ctx, d, id); err != nil {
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

	if err := Update(ctx, d, 999, Input{Caption: "x", Date: "2026-01-01T00:00"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("update missing: %v", err)
	}
	if err := Delete(ctx, d, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete missing: %v", err)
	}
}

func TestSharedTagSurvivesOtherPostDeletion(t *testing.T) {
	ctx, d := context.Background(), testDB(t)
	a := mustCreate(t, d, "a", "2026-01-01T00:00", "shared")
	mustCreate(t, d, "b", "2026-01-02T00:00", "shared")
	if err := Delete(ctx, d, a); err != nil {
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
