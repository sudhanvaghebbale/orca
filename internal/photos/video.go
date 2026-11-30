package photos

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	maxVideoSeconds = 30 * 60
	// videoTimeout bounds one conversion; the HTTP server's own write timeout is longer.
	videoTimeout = 15 * time.Minute
)

var (
	ErrNoFFmpeg         = errors.New("video needs ffmpeg, which isn't installed on this server")
	ErrUnsupportedVideo = errors.New("not a supported video (use MP4, MOV, WebM or MKV)")
	errConvert          = errors.New("the video could not be converted")
)

// videoFormats are the containers ffprobe may report. Anything else (playlists, image sequences,
// ...) is refused: a crafted file can make ffmpeg read other files or fetch URLs.
var videoFormats = map[string]bool{"mov,mp4,m4a,3gp,3g2,mj2": true, "matroska,webm": true}

// VideoSupported reports whether ffmpeg and ffprobe are installed.
func VideoSupported() bool {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			return false
		}
	}
	return true
}

type probeResult struct {
	Streams []struct{ Width, Height int }
	Format  struct {
		Name     string `json:"format_name"`
		Duration string
		Tags     map[string]string
	}
}

func probe(ctx context.Context, path string) (probeResult, error) {
	var pr probeResult
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-protocol_whitelist", "file", "-select_streams", "v:0",
		"-show_entries", "stream=width,height:format=format_name,duration:format_tags=creation_time,com.apple.quicktime.creationdate",
		"-of", "json", path).Output()
	if err != nil {
		return pr, ErrUnsupportedVideo
	}
	if err := json.Unmarshal(out, &pr); err != nil || len(pr.Streams) == 0 || !videoFormats[pr.Format.Name] {
		return pr, ErrUnsupportedVideo
	}
	return pr, nil
}

// takenAt reads when a video was shot. iPhones record local time with its offset; other cameras only
// UTC, which is shown in the server's time zone.
func takenAt(tags map[string]string) string {
	for _, tag := range []struct {
		key   string
		local bool
	}{{"com.apple.quicktime.creationdate", false}, {"creation_time", true}} {
		for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05-0700"} {
			if t, err := time.Parse(layout, tags[tag.key]); err == nil && t.Year() >= 1990 {
				if tag.local {
					t = t.Local()
				}
				return t.Format(dateLayout)
			}
		}
	}
	return ""
}

// run executes an ffmpeg tool, keeping its complaints in the log rather than showing them.
func run(ctx context.Context, stdout io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, "ffmpeg", append([]string{"-nostdin", "-v", "error", "-protocol_whitelist", "file"}, args...)...)
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = stdout, &stderr
	if err := cmd.Run(); err != nil {
		slog.Error("ffmpeg failed", "err", err, "output", strings.TrimSpace(stderr.String()))
		return errConvert
	}
	return nil
}

// IngestVideo converts an upload to an H.264/AAC MP4 (at most 1080p, with the index at the front so
// it starts playing at once) that plays in every browser, and stores it with a poster frame as its
// thumbnail. Nothing is left on disk if it fails.
func (s *Store) IngestVideo(ctx context.Context, src io.Reader, thumbEdge int) (Saved, error) {
	if !VideoSupported() {
		return Saved{}, ErrNoFFmpeg
	}
	ctx, cancel := context.WithTimeout(ctx, videoTimeout)
	defer cancel()

	// ffmpeg needs a file, and a video can be far too large to hold in memory.
	in, err := os.CreateTemp(s.dir, ".src-*")
	if err != nil {
		return Saved{}, err
	}
	defer os.Remove(in.Name())
	_, err = io.Copy(in, src)
	if cerr := in.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Saved{}, err
	}

	pr, err := probe(ctx, in.Name())
	if err != nil {
		return Saved{}, err
	}
	secs, _ := strconv.ParseFloat(pr.Format.Duration, 64)
	if secs > maxVideoSeconds {
		return Saved{}, fmt.Errorf("the video is longer than %d minutes", maxVideoSeconds/60)
	}

	base, err := newBase()
	if err != nil {
		return Saved{}, err
	}
	out := filepath.Join(s.dir, ".video-"+base)
	defer os.Remove(out)
	if err := run(ctx, nil, "-i", in.Name(), "-map", "0:v:0", "-map", "0:a:0?", "-vf", `scale=-2:min(1080\,ih)`,
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-pix_fmt", "yuv420p", "-c:a", "aac", "-b:a", "128k",
		"-movflags", "+faststart", "-f", "mp4", out); err != nil {
		return Saved{}, err
	}

	// The poster is a frame from a second in (or the middle of a shorter clip), shrunk like a photo's thumbnail.
	var frame bytes.Buffer
	at := strconv.FormatFloat(math.Min(1, secs/2), 'f', 2, 64)
	if err := run(ctx, &frame, "-ss", at, "-i", out, "-frames:v", "1", "-f", "image2pipe", "-c:v", "mjpeg", "-q:v", "2", "-"); err != nil {
		return Saved{}, err
	}
	p, err := process(frame.Bytes(), thumbEdge)
	if err != nil {
		return Saved{}, errConvert
	}

	if err := os.Rename(out, filepath.Join(s.dir, VideoName(base))); err != nil {
		return Saved{}, err
	}
	if err := s.write(ThumbName(base), p.thumb); err != nil {
		s.Remove(base)
		return Saved{}, err
	}
	return Saved{
		File: base, Width: p.width, Height: p.height, Meta: Meta{TakenAt: takenAt(pr.Format.Tags)},
		Video: true, Duration: int(math.Round(secs)),
	}, nil
}
