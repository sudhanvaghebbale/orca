package photos

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sudhanva/orca/internal/photos/phototest"
)

func listDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestIngestVideo(t *testing.T) {
	for _, container := range []string{"mp4", "mov", "matroska"} {
		t.Run(container, func(t *testing.T) {
			clip := phototest.Video(t, container)
			dir := t.TempDir()
			store, _ := NewStore(dir)

			saved, err := store.IngestVideo(context.Background(), bytes.NewReader(clip), 100)
			if err != nil {
				t.Fatal(err)
			}
			if !saved.Video || saved.Duration != 2 || saved.Width != 320 || saved.Height != 240 || saved.HasOriginal {
				t.Errorf("saved: %+v", saved)
			}
			// Exactly two files remain: the converted video and its poster. No temp files.
			if got := listDir(t, dir); len(got) != 2 {
				t.Errorf("files on disk: %v", got)
			}

			// The stored video is H.264/AAC in MP4 with the index up front, whatever went in.
			out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name,pix_fmt", "-of", "csv=p=0", filepath.Join(dir, VideoName(saved.File))).Output()
			if err != nil || !strings.Contains(string(out), "h264,yuv420p") || !strings.Contains(string(out), "aac") {
				t.Errorf("stored streams: %q (%v)", out, err)
			}
			head := make([]byte, 64<<10)
			f, _ := store.Open(VideoName(saved.File))
			n, _ := f.Read(head)
			f.Close()
			if bytes.Index(head[:n], []byte("moov")) < 0 {
				t.Error("the index (moov) is not at the front, so playback can't start before the whole file loads")
			}

			// The poster is a real JPEG no wider than the thumbnail size.
			th, err := store.Open(ThumbName(saved.File))
			if err != nil {
				t.Fatal(err)
			}
			defer th.Close()
			if img, err := jpeg.Decode(th); err != nil || img.Bounds().Dx() != 100 {
				t.Errorf("poster: %v", err)
			}

			store.Remove(saved.File)
			if got := listDir(t, dir); len(got) != 0 {
				t.Errorf("files left after Remove: %v", got)
			}
		})
	}
}

func TestIngestVideoRejectsAndCleansUp(t *testing.T) {
	phototest.Video(t, "mp4") // skips when ffmpeg is missing
	dir := t.TempDir()
	store, _ := NewStore(dir)

	for name, data := range map[string][]byte{
		"not a video": []byte("hello, this is a text file"),
		"empty":       nil,
		// A playlist can point ffmpeg at other files or URLs; it must be refused before anything is read.
		"playlist": []byte("#EXTM3U\n#EXT-X-VERSION:3\n#EXTINF:1,\n/etc/hosts\n#EXT-X-ENDLIST\n"),
		"image":    phototest.JPEG(t, 50, 50),
	} {
		if _, err := store.IngestVideo(context.Background(), bytes.NewReader(data), 100); !errors.Is(err, ErrUnsupportedVideo) {
			t.Errorf("%s: err = %v, want ErrUnsupportedVideo", name, err)
		}
	}
	if got := listDir(t, dir); len(got) != 0 {
		t.Errorf("files left behind: %v", got)
	}
}

func TestIngestVideoWithoutFFmpeg(t *testing.T) {
	clip := phototest.Video(t, "mp4")
	t.Setenv("PATH", t.TempDir()) // nothing on it
	store, _ := NewStore(t.TempDir())
	if VideoSupported() {
		t.Fatal("VideoSupported with an empty PATH")
	}
	if _, err := store.IngestVideo(context.Background(), bytes.NewReader(clip), 100); !errors.Is(err, ErrNoFFmpeg) {
		t.Errorf("err = %v, want ErrNoFFmpeg", err)
	}
}

func TestTakenAt(t *testing.T) {
	for name, tc := range map[string]struct {
		tags map[string]string
		want string
	}{
		"iPhone keeps local wall-clock time": {map[string]string{"com.apple.quicktime.creationdate": "2026-11-24T06:10:00+0530", "creation_time": "2026-11-24T00:40:00.000000Z"}, "2026-11-24T06:10"},
		"offset with a colon":                {map[string]string{"com.apple.quicktime.creationdate": "2026-11-24T06:10:00+05:30"}, "2026-11-24T06:10"},
		"none":                               {map[string]string{}, ""},
		"zero date is ignored":               {map[string]string{"creation_time": "1904-01-01T00:00:00.000000Z"}, ""},
		"garbage":                            {map[string]string{"creation_time": "yesterday"}, ""},
	} {
		if got := takenAt(tc.tags); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
