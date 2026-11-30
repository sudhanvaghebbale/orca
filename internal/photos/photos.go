// Package photos turns uploaded images into the files Orca serves (a display size, a thumbnail and,
// optionally, the untouched original), reads their EXIF metadata, and stores them on disk. Videos
// (video.go) are converted with ffmpeg to an MP4 plus a poster thumbnail, and stored the same way.
package photos

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"

	"github.com/disintegration/imaging"
	"github.com/rwcarlsen/goexif/exif"
	_ "golang.org/x/image/webp" // registers the WebP decoder with image.Decode
)

const (
	// DisplayEdge is the longest edge of the full-size image shown in the lightbox.
	DisplayEdge = 2000
	// maxPixels refuses decompression bombs: a small file can declare a gigantic canvas.
	maxPixels = 64_000_000

	displayQuality = 80
	thumbQuality   = 75
	dateLayout     = "2006-01-02T15:04"
)

var ErrUnsupported = errors.New("not a supported image (use JPEG, PNG, GIF or WebP)")

// Meta is the capture time and location read from EXIF. Zero values mean "not present".
type Meta struct {
	TakenAt string // naive local time, "2006-01-02T15:04"
	Lat     *float64
	Lon     *float64
}

// ReadMeta extracts what it can from EXIF data. data may be a whole JPEG or just a JPEG that
// holds an EXIF segment. A photo without usable EXIF is normal, so errors yield a zero Meta.
func ReadMeta(data []byte) Meta {
	var m Meta
	x, err := exif.Decode(bytes.NewReader(data))
	if err != nil {
		return m
	}
	if t, err := x.DateTime(); err == nil && !t.IsZero() {
		// Keep the wall-clock time the camera recorded; formatting in t's own location does that.
		m.TakenAt = t.Format(dateLayout)
	}
	if lat, lon, err := x.LatLong(); err == nil {
		m.Lat, m.Lon = &lat, &lon
	}
	return m
}

type processed struct {
	display, thumb []byte
	width, height  int
}

// process decodes an upload (honoring EXIF orientation), then returns an upright display JPEG
// no larger than DisplayEdge and a thumbnail no larger than thumbEdge. Re-encoding also strips
// EXIF (including GPS) from the served files.
func process(data []byte, thumbEdge int) (processed, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return processed{}, ErrUnsupported
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > maxPixels {
		return processed{}, fmt.Errorf("image is too large (%dx%d)", cfg.Width, cfg.Height)
	}
	img, err := imaging.Decode(bytes.NewReader(data), imaging.AutoOrientation(true))
	if err != nil {
		return processed{}, ErrUnsupported
	}

	// Fit only ever shrinks, so small images keep their size.
	display := imaging.Fit(img, DisplayEdge, DisplayEdge, imaging.Lanczos)
	thumb := imaging.Fit(display, thumbEdge, thumbEdge, imaging.Lanczos)

	var out processed
	if out.display, err = encodeJPEG(display, displayQuality); err != nil {
		return processed{}, err
	}
	if out.thumb, err = encodeJPEG(thumb, thumbQuality); err != nil {
		return processed{}, err
	}
	b := display.Bounds()
	out.width, out.height = b.Dx(), b.Dy()
	return out, nil
}

func encodeJPEG(img image.Image, quality int) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Store keeps photo files in one directory. Every photo has a random base name and up to three
// files: <base>.jpg (display), <base>_t.jpg (thumbnail) and <base>_o (original, if kept). A video
// has <base>.mp4 and a poster <base>_t.jpg instead.
type Store struct{ dir string }

func NewStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Store{dir: dir}, nil
}

func DisplayName(base string) string  { return base + ".jpg" }
func ThumbName(base string) string    { return base + "_t.jpg" }
func OriginalName(base string) string { return base + "_o" }
func VideoName(base string) string    { return base + ".mp4" }

// Saved describes a photo that has been written to disk.
type Saved struct {
	File        string // base name
	Width       int
	Height      int
	Meta        Meta
	HasOriginal bool
	Video       bool
	Duration    int // seconds, videos only
}

// Ingest processes one upload and writes its files. exifData, when non-empty, is the EXIF segment
// the browser pulled from the original before resizing it (resizing in a canvas drops EXIF);
// otherwise EXIF is read from the upload itself. If keepOriginal is set the upload is stored
// byte-for-byte as well. Nothing is left on disk if it fails.
func (s *Store) Ingest(upload, exifData []byte, keepOriginal bool, thumbEdge int) (Saved, error) {
	p, err := process(upload, thumbEdge)
	if err != nil {
		return Saved{}, err
	}
	meta := ReadMeta(exifData)
	if meta == (Meta{}) {
		meta = ReadMeta(upload)
	}

	base, err := newBase()
	if err != nil {
		return Saved{}, err
	}
	files := map[string][]byte{DisplayName(base): p.display, ThumbName(base): p.thumb}
	if keepOriginal {
		files[OriginalName(base)] = upload
	}
	for name, data := range files {
		if err := s.write(name, data); err != nil {
			s.Remove(base)
			return Saved{}, err
		}
	}
	return Saved{File: base, Width: p.width, Height: p.height, Meta: meta, HasOriginal: keepOriginal}, nil
}

// write is atomic: a crash never leaves a half-written file under a real name.
func (s *Store) write(name string, data []byte) error {
	tmp, err := os.CreateTemp(s.dir, ".upload-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(s.dir, name))
}

// Open returns a stored file by name. Names only ever come from the database, never from a request.
func (s *Store) Open(name string) (*os.File, error) {
	return os.Open(filepath.Join(s.dir, name))
}

// Remove deletes every file belonging to the given base names. Missing files are fine.
func (s *Store) Remove(bases ...string) {
	for _, base := range bases {
		for _, name := range []string{DisplayName(base), ThumbName(base), OriginalName(base), VideoName(base)} {
			os.Remove(filepath.Join(s.dir, name))
		}
	}
}

func newBase() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
