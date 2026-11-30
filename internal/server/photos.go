package server

import (
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/sudhanva/orca/internal/photos"
	"github.com/sudhanva/orca/internal/posts"
)

// handlePhoto serves one stored file of a photo. It sits behind the session guard, so photos are
// never publicly reachable. File names come from the database, never from the request.
func (s *Server) handlePhoto(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	ph, err := posts.GetPhoto(r.Context(), s.db, id)
	if err != nil {
		s.postError(w, r, err)
		return
	}

	var name, contentType string
	switch r.PathValue("kind") {
	case "thumb":
		name, contentType = photos.ThumbName(ph.File), "image/jpeg"
	case "full":
		name, contentType = photos.DisplayName(ph.File), "image/jpeg"
		if ph.Video {
			name, contentType = photos.VideoName(ph.File), "video/mp4" // http.ServeContent answers Range requests, so it can seek
		}
	case "original":
		if !ph.HasOriginal {
			http.NotFound(w, r)
			return
		}
		name = photos.OriginalName(ph.File) // format varies, so it is sniffed below
	default:
		http.NotFound(w, r)
		return
	}

	f, err := s.store.Open(name)
	if errors.Is(err, os.ErrNotExist) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	defer f.Close()

	if contentType == "" {
		head := make([]byte, 512)
		n, _ := io.ReadFull(f, head)
		contentType = http.DetectContentType(head[:n])
		if !strings.HasPrefix(contentType, "image/") {
			http.NotFound(w, r)
			return
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			serverError(w, err)
			return
		}
	}

	st, err := f.Stat()
	if err != nil {
		serverError(w, err)
		return
	}
	w.Header().Set("Content-Type", contentType)
	// Every photo has a random name and never changes, so browsers may keep it for good.
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeContent(w, r, name, st.ModTime(), f)
}
