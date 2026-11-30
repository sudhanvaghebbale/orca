package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/sudhanva/orca/internal/photos/phototest"
	"github.com/sudhanva/orca/internal/posts"
)

func TestVideoUploadAndPlayback(t *testing.T) {
	clip := phototest.Video(t, "mp4")
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)

	// The part is sent as a generic file, as some browsers do: the extension says it is a video.
	rec := e.upload(t, c, "/new", url.Values{"caption": {"Birthday"}, "location": {"Home"}, "date": {"2026-11-16T20:14"}},
		[]filePart{{"photo", "clip.mp4", clip}, photoPart(t, "still.jpg", 60, 60)})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	id := postIDFromLocation(t, rec.Header().Get("Location"))
	p, err := posts.Get(t.Context(), e.db, id)
	if err != nil || len(p.Photos) != 2 {
		t.Fatal(p, err)
	}
	if v := p.Photos[0]; !v.Video || v.Duration != 2 || v.Width != 320 || v.Height != 240 {
		t.Errorf("video: %+v", v)
	}
	if p.Photos[1].Video {
		t.Error("the photo was stored as a video")
	}
	vid := p.Photos[0].ID
	vidPath := "/photos/" + itoa(vid) + "/full"

	// The video is served as MP4, and ranges work, which is what lets a player seek.
	full := do(e.h, "GET", vidPath, nil, withCookie(c))
	if full.Code != 200 || full.Header().Get("Content-Type") != "video/mp4" || full.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("video: code=%d type=%q ranges=%q", full.Code, full.Header().Get("Content-Type"), full.Header().Get("Accept-Ranges"))
	}
	part := do(e.h, "GET", vidPath, nil, withCookie(c), func(r *http.Request) { r.Header.Set("Range", "bytes=0-99") })
	if part.Code != http.StatusPartialContent || part.Body.Len() != 100 || !strings.HasPrefix(part.Header().Get("Content-Range"), "bytes 0-99/") {
		t.Errorf("range: code=%d len=%d range=%q", part.Code, part.Body.Len(), part.Header().Get("Content-Range"))
	}
	// Its poster is a JPEG thumbnail, and neither is public.
	if th := do(e.h, "GET", "/photos/"+itoa(vid)+"/thumb", nil, withCookie(c)); th.Code != 200 || th.Header().Get("Content-Type") != "image/jpeg" {
		t.Errorf("poster: code=%d type=%q", th.Code, th.Header().Get("Content-Type"))
	}
	if rec := do(e.h, "GET", vidPath, nil); rec.Code != http.StatusSeeOther {
		t.Errorf("video served without a session: %d", rec.Code)
	}
	if rec := do(e.h, "GET", "/photos/"+itoa(vid)+"/original", nil, withCookie(c)); rec.Code != 404 {
		t.Errorf("original of a video: %d", rec.Code)
	}

	// The feed shows the poster with a play badge and the length; the grid does too.
	for _, path := range []string{"/", "/?view=grid"} {
		_, body := get(t, e.h, c, path)
		if !strings.Contains(body, `<span class="badge vid"><svg class="ic" aria-hidden="true"><use href="#i-play"/></svg>0:02</span>`) {
			t.Errorf("%s: no play badge", path)
		}
		if strings.Contains(body, "<video") {
			t.Errorf("%s: the page loads the video itself instead of its poster", path)
		}
	}
	// The dialog plays it with the browser's own controls; the photo beside it stays an image.
	_, dialog := get(t, e.h, c, "/p/"+itoa(id), htmx)
	want := `<video controls playsinline preload="metadata" poster="/photos/` + itoa(vid) + `/thumb?v=`
	if !strings.Contains(dialog, want) || !strings.Contains(dialog, `<img src="/photos/`) {
		t.Errorf("dialog: %s", dialog)
	}
	// The edit form lists it like any photo, so it can be removed.
	if _, form := get(t, e.h, c, "/p/"+itoa(id)+"/edit", htmx); !strings.Contains(form, `name="remove" value="`+itoa(vid)+`"`) {
		t.Error("edit form can't remove the video")
	}

	// Deleting the memory removes the video's files too.
	do(e.h, "POST", "/p/"+itoa(id)+"/delete", nil, withCookie(c))
	if n := fileCount(t, e.uploads); n != 0 {
		t.Errorf("%d files left after deleting", n)
	}
}

func TestVideoDateComesFromTheVideo(t *testing.T) {
	// No date typed in: the memory takes its date from the clip when it carries one, else now. The
	// generated clip has no creation tag, so this only checks that leaving the date blank still works.
	clip := phototest.Video(t, "mp4")
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)
	rec := e.upload(t, c, "/new", url.Values{"caption": {""}}, []filePart{{"photo", "clip.mov", clip}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestBadVideoIsRefusedWithoutResidue(t *testing.T) {
	phototest.Video(t, "mp4") // skips when ffmpeg is missing
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)

	rec := e.upload(t, c, "/new", url.Values{"caption": {"x"}}, []filePart{{"photo", "fake.mp4", []byte("this is not a video")}}, jsonAccept)
	var out struct{ Error string }
	json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(out.Error, "fake.mp4") || !strings.Contains(out.Error, "not a supported video") {
		t.Errorf("code=%d error=%q", rec.Code, out.Error)
	}
	if n := fileCount(t, e.uploads); n != 0 {
		t.Errorf("%d files left behind", n)
	}
	if _, body := get(t, e.h, c, "/"); strings.Contains(body, "Fake") || len(captions(body)) != 0 {
		t.Error("a memory was created")
	}
}

func TestVideoWithoutFFmpegSaysSo(t *testing.T) {
	clip := phototest.Video(t, "mp4")
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)
	t.Setenv("PATH", t.TempDir())

	rec := e.upload(t, c, "/new", url.Values{"caption": {"x"}}, []filePart{{"photo", "clip.mp4", clip}}, jsonAccept)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "needs ffmpeg") {
		t.Errorf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	// Photos still work without it.
	if rec := e.upload(t, c, "/new", url.Values{"caption": {"y"}}, []filePart{photoPart(t, "a.jpg", 50, 50)}); rec.Code != http.StatusSeeOther {
		t.Errorf("photo without ffmpeg: %d", rec.Code)
	}
}

func TestPhotoPickerAcceptsVideo(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	_, body := get(t, h, c, "/new")
	if !regexp.MustCompile(`name="photo" accept="image/\*,video/\*" multiple`).MatchString(body) {
		t.Error("the file picker does not offer videos")
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
