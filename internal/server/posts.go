package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/sudhanva/orca/internal/auth"
	"github.com/sudhanva/orca/internal/photos"
	"github.com/sudhanva/orca/internal/posts"
)

const (
	// formMemory is how much of a multipart body stays in RAM; the rest spills to temp files.
	formMemory = 8 << 20
	// maxPhotosPerRequest keeps one submission from tying up the server with an endless batch.
	maxPhotosPerRequest = 40
)

type originalLink struct {
	Num  int
	ID   int64
	File string
}

type postView struct {
	posts.Post
	Title     string
	DateLong  string
	Originals []originalLink
}

type postData struct {
	base
	Post postView
}

type formValues struct{ Caption, Location, Date, Tags string }

type formData struct {
	base
	Heading, Action, Error string
	Form                   formValues
	Photos                 []posts.Photo // existing photos (edit only)
	DateOptional           bool
	KeepOriginals          bool
	StoreGPS               bool
}

// --- forms ---

func (s *Server) newForm(v formValues, storeGPS bool, errMsg string) formData {
	return formData{
		base: base{Title: "New memory", App: true}, Heading: "New memory", Action: "/new",
		Error: errMsg, Form: v, DateOptional: true, KeepOriginals: s.cfg.KeepOriginals, StoreGPS: storeGPS,
	}
}

func (s *Server) editForm(p posts.Post, v formValues, storeGPS bool, errMsg string) formData {
	return formData{
		base: base{Title: "Edit memory", App: true}, Heading: "Edit memory", Action: "/p/" + strconv.FormatInt(p.ID, 10),
		Error: errMsg, Form: v, Photos: p.Photos, KeepOriginals: s.cfg.KeepOriginals, StoreGPS: storeGPS,
	}
}

func (s *Server) handleNewForm(w http.ResponseWriter, r *http.Request) {
	s.r.show(w, r, http.StatusOK, "post_form", s.newForm(formValues{}, s.cfg.StoreGPSDefault, ""))
}

func (s *Server) handleEditForm(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadPost(w, r)
	if !ok {
		return
	}
	s.r.show(w, r, http.StatusOK, "post_form", s.editForm(p, formValues{
		Caption: p.Caption, Location: p.Location, Date: p.Date, Tags: strings.Join(p.Tags, ", "),
	}, s.cfg.StoreGPSDefault, ""))
}

// submission is a parsed create/edit form: the text fields, the GPS switch and the ids of
// existing photos to remove. Uploaded files stay in r.MultipartForm until ingestUploads.
type submission struct {
	formValues
	storeGPS bool
	remove   []int64
}

func (s *Server) readSubmission(w http.ResponseWriter, r *http.Request) (submission, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, int64(s.cfg.MaxUploadMB)<<20)
	// Plain urlencoded forms are fine too; net/http removes multipart temp files after the handler.
	if err := r.ParseMultipartForm(formMemory); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			httpError(w, r, http.StatusRequestEntityTooLarge, fmt.Sprintf("That is more than the %d MB upload limit.", s.cfg.MaxUploadMB))
		} else {
			httpError(w, r, http.StatusBadRequest, "Couldn't read the form.")
		}
		return submission{}, false
	}
	sub := submission{
		formValues: formValues{
			Caption:  r.PostFormValue("caption"),
			Location: r.PostFormValue("location"),
			Date:     r.PostFormValue("date"),
			Tags:     r.PostFormValue("tags"),
		},
		storeGPS: r.PostFormValue("store_gps") == "on",
	}
	for _, v := range r.PostForm["remove"] {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			sub.remove = append(sub.remove, id)
		}
	}
	return sub, true
}

// ingestUploads processes every non-empty "photo" part (photos and videos alike). The browser sends a matching "exif" part
// for each photo (the EXIF it read from the original before shrinking it); both lists are in the
// same order. GPS is dropped here unless the post's switch is on. If any photo fails, the ones
// already written are removed.
func (s *Server) ingestUploads(r *http.Request, storeGPS bool) ([]posts.NewPhoto, error) {
	if r.MultipartForm == nil {
		return nil, nil
	}
	uploads, exifs := r.MultipartForm.File["photo"], r.MultipartForm.File["exif"]
	if len(uploads) > maxPhotosPerRequest {
		return nil, fmt.Errorf("Add up to %d photos at a time.", maxPhotosPerRequest)
	}
	var added []posts.NewPhoto
	for i, fh := range uploads {
		if fh.Size == 0 { // an untouched file input still submits one empty part
			continue
		}
		var exif *multipart.FileHeader
		if i < len(exifs) {
			exif = exifs[i]
		}
		saved, err := s.ingestOne(r.Context(), fh, exif)
		if err != nil {
			s.discard(added)
			return nil, fmt.Errorf("Couldn't use %q: %w", shortName(fh.Filename), err)
		}
		np := posts.NewPhoto{
			File: saved.File, Width: saved.Width, Height: saved.Height,
			TakenAt: saved.Meta.TakenAt, HasOriginal: saved.HasOriginal, Video: saved.Video, Duration: saved.Duration,
		}
		if storeGPS {
			np.Lat, np.Lon = saved.Meta.Lat, saved.Meta.Lon
		}
		added = append(added, np)
	}
	return added, nil
}

// isVideo goes by what the browser says the file is, or failing that its extension. Either may be
// wrong, which is fine: ffprobe checks what the file really is.
func isVideo(fh *multipart.FileHeader) bool {
	if strings.HasPrefix(fh.Header.Get("Content-Type"), "video/") {
		return true
	}
	switch strings.ToLower(filepath.Ext(fh.Filename)) {
	case ".mp4", ".m4v", ".mov", ".webm", ".mkv":
		return true
	}
	return false
}

// ingestOne converts and stores one upload (a photo, or a video with ffmpeg), waiting its turn if
// other uploads are being processed. Decoding a large photo takes hundreds of megabytes and
// converting a video takes a lot of CPU, so only a couple run at once.
func (s *Server) ingestOne(ctx context.Context, fh, exif *multipart.FileHeader) (photos.Saved, error) {
	select {
	case s.ingest <- struct{}{}:
		defer func() { <-s.ingest }()
	case <-ctx.Done():
		return photos.Saved{}, ctx.Err()
	}
	if isVideo(fh) {
		f, err := fh.Open()
		if err != nil {
			return photos.Saved{}, err
		}
		defer f.Close()
		return s.store.IngestVideo(ctx, f, s.cfg.ThumbSize)
	}
	data, err := readPart(fh)
	if err != nil {
		return photos.Saved{}, err
	}
	var exifData []byte
	if exif != nil && exif.Size > 0 {
		exifData, _ = readPart(exif)
	}
	return s.store.Ingest(data, exifData, s.cfg.KeepOriginals, s.cfg.ThumbSize)
}

func readPart(fh *multipart.FileHeader) ([]byte, error) {
	f, err := fh.Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func shortName(name string) string {
	name = filepath.Base(name)
	if len(name) > 60 {
		name = name[:60] + "…"
	}
	return name
}

// discard removes the files of photos that never made it into the database.
func (s *Server) discard(added []posts.NewPhoto) {
	bases := make([]string, len(added))
	for i, a := range added {
		bases[i] = a.File
	}
	s.store.Remove(bases...)
}

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	sub, ok := s.readSubmission(w, r)
	if !ok {
		return
	}
	fail := func(msg string) { s.failForm(w, r, s.newForm(sub.formValues, sub.storeGPS, msg)) }

	in, err := posts.Clean(sub.Caption, sub.Location, sub.Date, sub.Tags, true)
	if err != nil {
		fail(err.Error())
		return
	}
	added, err := s.ingestUploads(r, sub.storeGPS)
	if err != nil {
		fail(err.Error())
		return
	}
	id, err := posts.Create(r.Context(), s.db, in, added)
	if err != nil {
		s.discard(added)
		if errors.Is(err, posts.ErrEmptyPost) {
			fail(err.Error())
			return
		}
		s.internalError(w, r, err)
		return
	}
	done(w, r, home(r)+"#m"+strconv.FormatInt(id, 10))
}

func (s *Server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadPost(w, r)
	if !ok {
		return
	}
	sub, ok := s.readSubmission(w, r)
	if !ok {
		return
	}
	fail := func(msg string) { s.failForm(w, r, s.editForm(p, sub.formValues, sub.storeGPS, msg)) }

	in, err := posts.Clean(sub.Caption, sub.Location, sub.Date, sub.Tags, false)
	if err != nil {
		fail(err.Error())
		return
	}
	added, err := s.ingestUploads(r, sub.storeGPS)
	if err != nil {
		fail(err.Error())
		return
	}
	removed, err := posts.Update(r.Context(), s.db, p.ID, in, sub.remove, added)
	if err != nil {
		s.discard(added)
		switch {
		case errors.Is(err, posts.ErrEmptyPost):
			fail(err.Error())
		default:
			s.postError(w, r, err)
		}
		return
	}
	s.store.Remove(removed...)
	done(w, r, home(r)+"#m"+strconv.FormatInt(p.ID, 10))
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := s.postID(w, r)
	if !ok {
		return
	}
	files, err := posts.Delete(r.Context(), s.db, id)
	if err != nil {
		s.postError(w, r, err)
		return
	}
	s.store.Remove(files...)
	auth.Redirect(w, r, home(r))
}

// --- responses: the upload script asks for JSON, everything else gets HTML ---

func wantsJSON(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "application/json")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// httpError reports a problem as JSON for the upload script and as plain text otherwise.
func httpError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if wantsJSON(r) {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	http.Error(w, msg, status)
}

// failForm answers a rejected submission: a JSON error, or the form again with the input kept.
func (s *Server) failForm(w http.ResponseWriter, r *http.Request, data formData) {
	if wantsJSON(r) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": data.Error})
		return
	}
	s.r.page(w, http.StatusUnprocessableEntity, "post_form", data)
}

func done(w http.ResponseWriter, r *http.Request, url string) {
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, map[string]string{"redirect": url})
		return
	}
	http.Redirect(w, r, url, http.StatusSeeOther)
}

func (s *Server) postID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.notFound(w, r)
		return 0, false
	}
	return id, true
}

func (s *Server) loadPost(w http.ResponseWriter, r *http.Request) (posts.Post, bool) {
	id, ok := s.postID(w, r)
	if !ok {
		return posts.Post{}, false
	}
	p, err := posts.Get(r.Context(), s.db, id)
	if err != nil {
		s.postError(w, r, err)
		return p, false
	}
	return p, true
}

func (s *Server) postError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, posts.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	s.internalError(w, r, err)
}
