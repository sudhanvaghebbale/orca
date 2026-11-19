package importer

import (
	"bytes"
	"context"
	"database/sql"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/sudhanva/orca/internal/db"
	"github.com/sudhanva/orca/internal/photos"
	"github.com/sudhanva/orca/internal/photos/phototest"
	"github.com/sudhanva/orca/internal/posts"
)

func write(t *testing.T, root, rel string, data []byte, mtime time.Time) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if !mtime.IsZero() {
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
}

func pngBytes(t *testing.T) []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 30, 20))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type env struct {
	db      *sql.DB
	store   *photos.Store
	uploads string
}

func newEnv(t *testing.T) env {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "photos.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	uploads := filepath.Join(t.TempDir(), "uploads")
	store, err := photos.NewStore(uploads)
	if err != nil {
		t.Fatal(err)
	}
	return env{d, store, uploads}
}

func (e env) run(t *testing.T, dir string, opt Options) Result {
	t.Helper()
	if opt.ThumbSize == 0 {
		opt.ThumbSize = 100
	}
	res, err := Run(context.Background(), e.db, e.store, dir, opt)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (e env) files(t *testing.T) int {
	entries, err := os.ReadDir(e.uploads)
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

// sampleFolder builds:
//   - a1.jpg      EXIF 2026-11-17 14:03 with GPS
//   - a2.jpg      no EXIF, modified 2026-11-17 20:00          (same day as a1)
//   - a1_copy.jpg byte-for-byte copy of a1.jpg                 (duplicate)
//   - b.png       no EXIF, modified 2026-10-01 09:00
//   - nested/c.JPG no EXIF, modified 2026-10-01 10:00           (same day as b, upper-case extension)
//   - bad.jpg     not an image                                  (fails)
//   - notes.txt, .hidden/x.jpg, .DS_Store.jpg                   (ignored)
func sampleFolder(t *testing.T) string {
	root := t.TempDir()
	loc := time.Local
	a1 := phototest.WithExif(phototest.JPEG(t, 120, 80), phototest.ExifSegment(1, true))
	write(t, root, "a1.jpg", a1, time.Date(2020, 1, 1, 0, 0, 0, 0, loc)) // mtime must lose to EXIF
	write(t, root, "a2.jpg", phototest.JPEG(t, 90, 90), time.Date(2026, 11, 17, 20, 0, 0, 0, loc))
	write(t, root, "a1_copy.jpg", a1, time.Time{})
	write(t, root, "b.png", pngBytes(t), time.Date(2026, 10, 1, 9, 0, 0, 0, loc))
	write(t, root, "nested/c.JPG", phototest.JPEG(t, 70, 70), time.Date(2026, 10, 1, 10, 0, 0, 0, loc))
	write(t, root, "bad.jpg", []byte("definitely not a jpeg"), time.Date(2026, 5, 5, 5, 0, 0, 0, loc))
	write(t, root, "notes.txt", []byte("hello"), time.Time{})
	write(t, root, ".hidden/x.jpg", phototest.JPEG(t, 50, 50), time.Time{})
	write(t, root, ".DS_Store.jpg", phototest.JPEG(t, 50, 50), time.Time{})
	return root
}

func TestImportGroupsByDayAndSkipsDuplicates(t *testing.T) {
	e := newEnv(t)
	dir := sampleFolder(t)

	res := e.run(t, dir, Options{Tags: []string{"imported"}})
	if want := (Result{Posts: 2, Photos: 4, Duplicates: 1, Failed: 1}); res != want {
		t.Fatalf("result = %+v, want %+v", res, want)
	}
	// 4 photos x (display + thumbnail); nothing left behind for the bad file.
	if n := e.files(t); n != 8 {
		t.Errorf("%d files on disk, want 8", n)
	}

	list, _, err := posts.List(context.Background(), e.db, posts.Filter{}, nil, 10)
	if err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
	nov, oct := list[0], list[1] // newest first
	if nov.Date != "2026-11-17T14:03" || len(nov.Photos) != 2 {
		t.Errorf("november post: date=%q photos=%d", nov.Date, len(nov.Photos))
	}
	if oct.Date != "2026-10-01T09:00" || len(oct.Photos) != 2 {
		t.Errorf("october post: date=%q photos=%d", oct.Date, len(oct.Photos))
	}
	if !reflect.DeepEqual(nov.Tags, []string{"imported"}) || nov.Caption != "" {
		t.Errorf("tags/caption: %v %q", nov.Tags, nov.Caption)
	}
	// Photos within a day are ordered by time: the EXIF 14:03 one before the 20:00 one.
	if nov.Photos[0].TakenAt != phototest.TakenAt || nov.Photos[1].TakenAt != "" {
		t.Errorf("photo order in november post: %+v", nov.Photos)
	}
	// GPS is dropped unless asked for.
	for _, p := range list {
		for _, ph := range p.Photos {
			if ph.Lat != nil || ph.Lon != nil {
				t.Errorf("GPS stored without StoreGPS: %+v", ph)
			}
		}
	}
}

func TestReimportIsIdempotent(t *testing.T) {
	e := newEnv(t)
	dir := sampleFolder(t)
	e.run(t, dir, Options{})

	// Second run: the 4 imported photos and the copy are duplicates; only the bad file fails again.
	res := e.run(t, dir, Options{})
	if want := (Result{Duplicates: 5, Failed: 1}); res != want {
		t.Errorf("rerun result = %+v, want %+v", res, want)
	}
	list, _, _ := posts.List(context.Background(), e.db, posts.Filter{}, nil, 10)
	if len(list) != 2 || e.files(t) != 8 {
		t.Errorf("rerun changed things: %d posts, %d files", len(list), e.files(t))
	}

	// A new photo added later is imported on its own.
	write(t, dir, "d.jpg", phototest.JPEG(t, 60, 60), time.Date(2026, 12, 25, 8, 0, 0, 0, time.Local))
	res = e.run(t, dir, Options{})
	if res.Posts != 1 || res.Photos != 1 {
		t.Errorf("incremental result = %+v", res)
	}
}

func TestImportStoresGPSWhenAsked(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	write(t, dir, "a1.jpg", phototest.WithExif(phototest.JPEG(t, 120, 80), phototest.ExifSegment(1, true)), time.Time{})
	e.run(t, dir, Options{StoreGPS: true})

	list, _, _ := posts.List(context.Background(), e.db, posts.Filter{}, nil, 10)
	if len(list) != 1 || list[0].Photos[0].Lat == nil {
		t.Fatalf("GPS not stored: %+v", list)
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	e := newEnv(t)
	res := e.run(t, sampleFolder(t), Options{DryRun: true})
	// A dry run doesn't decode images, so it can't tell that bad.jpg is corrupt: it counts that
	// file, and the day it falls on, which a real run would not.
	if want := (Result{Posts: 3, Photos: 5, Duplicates: 1}); res != want {
		t.Errorf("dry-run result = %+v, want %+v", res, want)
	}
	if list, _, _ := posts.List(context.Background(), e.db, posts.Filter{}, nil, 10); len(list) != 0 || e.files(t) != 0 {
		t.Errorf("dry run wrote data: %d posts, %d files", len(list), e.files(t))
	}
}

func TestImportEmptyAndKeepOriginals(t *testing.T) {
	e := newEnv(t)
	if res := e.run(t, t.TempDir(), Options{}); res != (Result{}) {
		t.Errorf("empty folder: %+v", res)
	}

	dir := t.TempDir()
	write(t, dir, "a.jpg", phototest.JPEG(t, 80, 60), time.Time{})
	e.run(t, dir, Options{KeepOriginals: true})
	if n := e.files(t); n != 3 {
		t.Errorf("%d files with KeepOriginals, want 3", n)
	}
}

func TestImportStopsOnCancel(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Run(ctx, e.db, e.store, sampleFolder(t), Options{ThumbSize: 100}); err == nil {
		t.Error("cancelled run returned no error")
	}
}
