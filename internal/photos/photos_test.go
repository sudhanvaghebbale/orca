package photos

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/sudhanva/orca/internal/photos/phototest"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-3 }

func TestReadMeta(t *testing.T) {
	data := phototest.WithExif(phototest.JPEG(t, 10, 10), phototest.ExifSegment(1, true))
	m := ReadMeta(data)
	if m.TakenAt != "2026-11-17T14:03" {
		t.Errorf("TakenAt = %q", m.TakenAt)
	}
	if m.Lat == nil || m.Lon == nil || !near(*m.Lat, 38.7223) || !near(*m.Lon, -9.1390) {
		t.Errorf("GPS = %v, %v", m.Lat, m.Lon)
	}

	noGPS := ReadMeta(phototest.WithExif(phototest.JPEG(t, 10, 10), phototest.ExifSegment(1, false)))
	if noGPS.TakenAt == "" || noGPS.Lat != nil {
		t.Errorf("no-GPS meta wrong: %+v", noGPS)
	}

	if m := ReadMeta([]byte("not an image")); m != (Meta{}) {
		t.Errorf("garbage gave %+v", m)
	}
	if m := ReadMeta(phototest.JPEG(t, 10, 10)); m != (Meta{}) {
		t.Errorf("EXIF-less JPEG gave %+v", m)
	}
}

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "uploads")
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func decodeFile(t *testing.T, dir, name string) image.Image {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := jpeg.Decode(f)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return img
}

func TestIngestResizesAndStripsExif(t *testing.T) {
	s, dir := newStore(t)
	upload := phototest.WithExif(phototest.JPEG(t, 3000, 2000), phototest.ExifSegment(1, true))

	got, err := s.Ingest(upload, nil, false, 200)
	if err != nil {
		t.Fatal(err)
	}
	if got.Width != 2000 || got.Height != 1333 {
		t.Errorf("display size = %dx%d", got.Width, got.Height)
	}
	if got.HasOriginal {
		t.Error("original kept unexpectedly")
	}
	if got.Meta.TakenAt != "2026-11-17T14:03" || got.Meta.Lat == nil {
		t.Errorf("meta from upload not read: %+v", got.Meta)
	}

	if b := decodeFile(t, dir, DisplayName(got.File)).Bounds(); b.Dx() != 2000 || b.Dy() != 1333 {
		t.Errorf("display file = %v", b)
	}
	if b := decodeFile(t, dir, ThumbName(got.File)).Bounds(); b.Dx() != 200 || b.Dy() > 200 {
		t.Errorf("thumb file = %v", b)
	}
	// The served files must not leak the location.
	for _, name := range []string{DisplayName(got.File), ThumbName(got.File)} {
		data, _ := os.ReadFile(filepath.Join(dir, name))
		if ReadMeta(data) != (Meta{}) {
			t.Errorf("%s still carries EXIF", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, OriginalName(got.File))); !os.IsNotExist(err) {
		t.Error("original file written")
	}
}

func TestIngestKeepsSmallImagesAndOriginal(t *testing.T) {
	s, dir := newStore(t)
	upload := phototest.JPEG(t, 300, 200)
	got, err := s.Ingest(upload, nil, true, 200)
	if err != nil {
		t.Fatal(err)
	}
	if got.Width != 300 || got.Height != 200 {
		t.Errorf("small image resized: %dx%d", got.Width, got.Height)
	}
	orig, err := os.ReadFile(filepath.Join(dir, OriginalName(got.File)))
	if err != nil || !bytes.Equal(orig, upload) || !got.HasOriginal {
		t.Errorf("original not stored byte-for-byte (err=%v)", err)
	}
}

func TestIngestAppliesExifOrientation(t *testing.T) {
	s, _ := newStore(t)
	// Orientation 6 means "rotate 90° clockwise to view", so a 40x20 file displays as 20x40.
	upload := phototest.WithExif(phototest.JPEG(t, 40, 20), phototest.ExifSegment(6, false))
	got, err := s.Ingest(upload, nil, false, 200)
	if err != nil {
		t.Fatal(err)
	}
	if got.Width != 20 || got.Height != 40 {
		t.Errorf("orientation ignored: %dx%d", got.Width, got.Height)
	}
}

func TestIngestPrefersBrowserSuppliedExif(t *testing.T) {
	s, _ := newStore(t)
	// A canvas-resized upload has no EXIF; the browser sends the original's segment separately.
	resized := phototest.JPEG(t, 100, 80)
	segment := append(append([]byte{0xFF, 0xD8}, phototest.ExifSegment(1, true)...), 0xFF, 0xD9)

	got, err := s.Ingest(resized, segment, false, 50)
	if err != nil {
		t.Fatal(err)
	}
	if got.Meta.TakenAt != "2026-11-17T14:03" || got.Meta.Lon == nil {
		t.Errorf("meta from separate EXIF part not used: %+v", got.Meta)
	}
}

func TestIngestRejectsBadInputLeavingNoFiles(t *testing.T) {
	s, dir := newStore(t)

	if _, err := s.Ingest([]byte("<html>not an image</html>"), nil, true, 200); err != ErrUnsupported {
		t.Errorf("text upload: %v", err)
	}

	// A tiny file that declares a 70000x70000 canvas must be refused before decoding.
	if _, err := s.Ingest(hugePNGHeader(70000, 70000), nil, false, 200); err == nil {
		t.Error("decompression bomb accepted")
	}

	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("%d files left behind", len(entries))
	}
}

func hugePNGHeader(w, h uint32) []byte {
	var buf bytes.Buffer
	buf.Write([]byte("\x89PNG\r\n\x1a\n"))
	ihdr := new(bytes.Buffer)
	binary.Write(ihdr, binary.BigEndian, w)
	binary.Write(ihdr, binary.BigEndian, h)
	ihdr.Write([]byte{8, 2, 0, 0, 0}) // 8-bit RGB
	binary.Write(&buf, binary.BigEndian, uint32(ihdr.Len()))
	chunk := append([]byte("IHDR"), ihdr.Bytes()...)
	buf.Write(chunk)
	binary.Write(&buf, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	return buf.Bytes()
}

func TestRemoveDeletesAllFiles(t *testing.T) {
	s, dir := newStore(t)
	got, err := s.Ingest(phototest.JPEG(t, 50, 50), nil, true, 20)
	if err != nil {
		t.Fatal(err)
	}
	s.Remove(got.File, "does-not-exist")
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("%d files left", len(entries))
	}
}
