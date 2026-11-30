// Package phototest builds small JPEGs and EXIF blocks for tests, so no binary fixtures are needed.
package phototest

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// What ExifSegment encodes, for assertions.
const (
	TakenAt = "2026-11-17T14:03"
	Lat     = 38.7223 // 38°43'20.28" N
	Lon     = -9.1390 // 9°8'20.40" W
)

func JPEG(t testing.TB, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x % 256), uint8(y % 256), 128, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// ExifSegment builds a JPEG APP1 segment with a big-endian TIFF holding an orientation, a
// DateTimeOriginal ("2026:11:17 14:03:00") and GPS 38°43'20.28"N, 9°8'20.40"W.
func ExifSegment(orientation uint16, withGPS bool) []byte {
	be := binary.BigEndian
	var tiff bytes.Buffer
	put := func(v any) { binary.Write(&tiff, be, v) }
	entry := func(tag, typ uint16, count, value uint32) { put(tag); put(typ); put(count); put(value) }

	tiff.WriteString("MM")
	put(uint16(42))
	put(uint32(8)) // IFD0 at offset 8

	// IFD0 (8..50): Orientation, ExifIFD pointer, GPS pointer.
	n := uint16(2)
	if withGPS {
		n = 3
	}
	put(n)
	entry(0x0112, 3, 1, uint32(orientation)<<16)
	entry(0x8769, 4, 1, 50)
	if withGPS {
		entry(0x8825, 4, 1, 88)
	}
	for tiff.Len() < 50 {
		tiff.WriteByte(0) // next-IFD offset and padding
	}

	// Exif IFD (50..88): DateTimeOriginal, whose 20 bytes live at offset 68.
	put(uint16(1))
	entry(0x9003, 2, 20, 68)
	put(uint32(0))
	tiff.WriteString("2026:11:17 14:03:00\x00")

	if withGPS {
		// GPS IFD at 88: refs inline, coordinates at 142 and 166.
		put(uint16(4))
		entry(0x0001, 2, 2, 'N'<<24)
		entry(0x0002, 5, 3, 142)
		entry(0x0003, 2, 2, 'W'<<24)
		entry(0x0004, 5, 3, 166)
		put(uint32(0))
		for _, r := range [][2]uint32{{38, 1}, {43, 1}, {2028, 100}, {9, 1}, {8, 1}, {2040, 100}} {
			put(r[0])
			put(r[1])
		}
	}

	var seg bytes.Buffer
	seg.Write([]byte{0xFF, 0xE1})
	binary.Write(&seg, be, uint16(2+6+tiff.Len()))
	seg.WriteString("Exif\x00\x00")
	seg.Write(tiff.Bytes())
	return seg.Bytes()
}

// WithExif inserts an EXIF segment straight after a JPEG's SOI marker.
func WithExif(jpegData, segment []byte) []byte {
	out := append([]byte{}, jpegData[:2]...)
	out = append(out, segment...)
	return append(out, jpegData[2:]...)
}

// ExifOnly wraps an EXIF segment as a minimal JPEG (SOI + APP1 + EOI), the shape the upload
// script sends when it separates EXIF from a resized photo.
func ExifOnly(segment []byte) []byte {
	return append(append([]byte{0xFF, 0xD8}, segment...), 0xFF, 0xD9)
}

// Video makes a two-second 320x240 clip with sound in the given container ("mp4", "mov" or
// "matroska") using ffmpeg, and skips the test when ffmpeg isn't installed.
func Video(t testing.TB, container string) []byte {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	out := filepath.Join(t.TempDir(), "clip")
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=duration=2:size=320x240:rate=15",
		"-f", "lavfi", "-i", "sine=duration=2", "-pix_fmt", "yuv420p", "-c:v", "libx264", "-c:a", "aac", "-f", container, out)
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, msg)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
