package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sudhanva/orca/internal/auth"
	"github.com/sudhanva/orca/internal/photos"
	"github.com/sudhanva/orca/internal/posts"
)

const (
	feedPageSize = 20
	// maxThumbs is how many photos a feed card previews; the rest show as "+N".
	maxThumbs = 4
	// formMemory is how much of a multipart body stays in RAM; the rest spills to temp files.
	formMemory = 8 << 20
)

type feedItem struct {
	posts.Post
	Heading   string // month heading, set only on the first post of each month
	DateLabel string
	Thumbs    []posts.Photo
	More      int
}

type monthOption struct {
	Value, Label string
	Selected     bool
}

type feedData struct {
	base
	Items []feedItem
	Next  string // URL of the next page (filters included), empty on the last page

	Action   string // where the search form submits: "/" or "/tag/<name>"
	Query    string
	Tag      string
	Months   []monthOption
	Filtered bool
}

type originalLink struct {
	Num  int
	ID   int64
	File string
}

type postView struct {
	posts.Post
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
	Heading, Action, Submit, Cancel, Error string
	Form                                   formValues
	Photos                                 []posts.Photo // existing photos (edit only)
	DateOptional                           bool
	KeepOriginals                          bool
	StoreGPS                               bool
}

func parseDate(date string) time.Time {
	t, _ := time.Parse(posts.DateLayout, date)
	return t
}

// buildItems adds a month heading wherever the month changes. prevMonth is the month of the post
// just before this page ("" for the first page) so a heading isn't repeated across pages.
func buildItems(list []posts.Post, prevMonth string) []feedItem {
	items := make([]feedItem, 0, len(list))
	for _, p := range list {
		item := feedItem{Post: p, DateLabel: parseDate(p.Date).Format("2 Jan 2006"), Thumbs: p.Photos}
		if len(p.Photos) > maxThumbs {
			item.Thumbs, item.More = p.Photos[:maxThumbs], len(p.Photos)-maxThumbs
		}
		if month := p.Date[:7]; month != prevMonth {
			item.Heading = parseDate(p.Date).Format("January 2006")
			prevMonth = month
		}
		items = append(items, item)
	}
	return items
}

func (s *Server) handleFeed(w http.ResponseWriter, r *http.Request) { s.renderFeed(w, r, "") }

func (s *Server) handleTag(w http.ResponseWriter, r *http.Request) {
	s.renderFeed(w, r, strings.ToLower(r.PathValue("name")))
}

// renderFeed serves the feed, optionally narrowed by a tag (from the path) and by ?q= and ?month=.
// htmx follow-up requests (?after=) get just the next page of posts.
func (s *Server) renderFeed(w http.ResponseWriter, r *http.Request, tag string) {
	q := r.URL.Query()
	f := posts.Filter{Query: strings.TrimSpace(q.Get("q")), Tag: tag}
	if m := q.Get("month"); m != "" {
		if !posts.ValidMonth(m) {
			http.Error(w, "Bad request", http.StatusBadRequest)
			return
		}
		f.Month = m
	}

	var after *posts.Cursor
	prevMonth := ""
	if v := q.Get("after"); v != "" {
		c, ok := posts.ParseCursor(v)
		if !ok {
			http.Error(w, "Bad request", http.StatusBadRequest)
			return
		}
		after, prevMonth = &c, c.Date[:7]
	}

	list, next, err := posts.List(r.Context(), s.db, f, after, feedPageSize)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	path := "/"
	if tag != "" {
		path = "/tag/" + url.PathEscape(tag)
	}
	data := feedData{
		Items: buildItems(list, prevMonth), Action: path, Query: f.Query, Tag: tag,
		Filtered: f.Query != "" || f.Tag != "" || f.Month != "",
	}
	if next != nil {
		data.Next = nextURL(path, f, next)
	}

	if after != nil && r.Header.Get("HX-Request") == "true" {
		s.r.fragment(w, http.StatusOK, "feed", "feed_page", data)
		return
	}

	months, err := posts.Months(r.Context(), s.db, f)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	for _, m := range months {
		data.Months = append(data.Months, monthOption{
			Value:    m.Month,
			Label:    fmt.Sprintf("%s (%d)", parseDate(m.Month+"-01T00:00").Format("January 2006"), m.Count),
			Selected: m.Month == f.Month,
		})
	}
	switch {
	case tag != "":
		data.Title = "#" + tag
	case f.Query != "":
		data.Title = "Search"
	}
	s.r.page(w, http.StatusOK, "feed", data)
}

// nextURL is the link the infinite-scroll sentinel follows: same page, same filters, next cursor.
func nextURL(path string, f posts.Filter, next *posts.Cursor) string {
	v := url.Values{}
	if f.Query != "" {
		v.Set("q", f.Query)
	}
	if f.Month != "" {
		v.Set("month", f.Month)
	}
	v.Set("after", next.String())
	return path + "?" + v.Encode()
}

func (s *Server) handlePost(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadPost(w, r)
	if !ok {
		return
	}
	view := postView{Post: p, DateLong: parseDate(p.Date).Format("Monday, 2 January 2006 · 15:04")}
	for i, ph := range p.Photos {
		if ph.HasOriginal {
			view.Originals = append(view.Originals, originalLink{Num: i + 1, ID: ph.ID, File: ph.File})
		}
	}
	s.r.page(w, http.StatusOK, "post", postData{base: base{"Memory"}, Post: view})
}

// --- forms ---

func (s *Server) newForm(v formValues, storeGPS bool, errMsg string) formData {
	return formData{
		base: base{"New memory"}, Heading: "New memory", Action: "/new", Submit: "Save", Cancel: "/",
		Error: errMsg, Form: v, DateOptional: true, KeepOriginals: s.cfg.KeepOriginals, StoreGPS: storeGPS,
	}
}

func (s *Server) editForm(p posts.Post, v formValues, storeGPS bool, errMsg string) formData {
	url := "/p/" + strconv.FormatInt(p.ID, 10)
	return formData{
		base: base{"Edit memory"}, Heading: "Edit memory", Action: url, Submit: "Save", Cancel: url,
		Error: errMsg, Form: v, Photos: p.Photos, KeepOriginals: s.cfg.KeepOriginals, StoreGPS: storeGPS,
	}
}

func (s *Server) handleNewForm(w http.ResponseWriter, r *http.Request) {
	s.r.page(w, http.StatusOK, "post_form", s.newForm(formValues{}, s.cfg.StoreGPSDefault, ""))
}

func (s *Server) handleEditForm(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadPost(w, r)
	if !ok {
		return
	}
	s.r.page(w, http.StatusOK, "post_form", s.editForm(p, formValues{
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

// ingestUploads processes every non-empty "photo" part. The browser sends a matching "exif" part
// for each photo (the EXIF it read from the original before shrinking it); both lists are in the
// same order. GPS is dropped here unless the post's switch is on. If any photo fails, the ones
// already written are removed.
func (s *Server) ingestUploads(r *http.Request, storeGPS bool) ([]posts.NewPhoto, error) {
	if r.MultipartForm == nil {
		return nil, nil
	}
	uploads, exifs := r.MultipartForm.File["photo"], r.MultipartForm.File["exif"]
	var added []posts.NewPhoto
	for i, fh := range uploads {
		if fh.Size == 0 { // an untouched file input still submits one empty part
			continue
		}
		data, err := readPart(fh)
		var exifData []byte
		if i < len(exifs) && exifs[i].Size > 0 {
			exifData, _ = readPart(exifs[i])
		}
		var saved photos.Saved
		if err == nil {
			saved, err = s.store.Ingest(data, exifData, s.cfg.KeepOriginals, s.cfg.ThumbSize)
		}
		if err != nil {
			s.discard(added)
			return nil, fmt.Errorf("Couldn't use %q: %w", shortName(fh.Filename), err)
		}
		np := posts.NewPhoto{
			File: saved.File, Width: saved.Width, Height: saved.Height,
			TakenAt: saved.Meta.TakenAt, HasOriginal: saved.HasOriginal,
		}
		if storeGPS {
			np.Lat, np.Lon = saved.Meta.Lat, saved.Meta.Lon
		}
		added = append(added, np)
	}
	return added, nil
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
	done(w, r, "/p/"+strconv.FormatInt(id, 10))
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
	done(w, r, "/p/"+strconv.FormatInt(p.ID, 10))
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
	auth.Redirect(w, r, "/")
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
