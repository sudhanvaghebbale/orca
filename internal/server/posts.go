package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sudhanva/orca/internal/auth"
	"github.com/sudhanva/orca/internal/posts"
)

const feedPageSize = 20

// maxFormBytes bounds text-only post forms; photo uploads get their own limit later.
const maxFormBytes = 64 << 10

type feedItem struct {
	posts.Post
	Heading   string // month heading, set only on the first post of each month
	DateLabel string
}

type feedData struct {
	base
	Items []feedItem
	Next  string // cursor for the next page, empty on the last page
}

type postView struct {
	posts.Post
	DateLong string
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
		item := feedItem{Post: p, DateLabel: parseDate(p.Date).Format("2 Jan 2006")}
		if month := p.Date[:7]; month != prevMonth {
			item.Heading = parseDate(p.Date).Format("January 2006")
			prevMonth = month
		}
		items = append(items, item)
	}
	return items
}

func (s *Server) handleFeed(w http.ResponseWriter, r *http.Request) {
	var after *posts.Cursor
	prevMonth := ""
	if v := r.URL.Query().Get("after"); v != "" {
		c, ok := posts.ParseCursor(v)
		if !ok {
			http.Error(w, "Bad request", http.StatusBadRequest)
			return
		}
		after, prevMonth = &c, c.Date[:7]
	}

	list, next, err := posts.List(r.Context(), s.db, after, feedPageSize)
	if err != nil {
		serverError(w, err)
		return
	}
	data := feedData{Items: buildItems(list, prevMonth)}
	if next != nil {
		data.Next = next.String()
	}

	if after != nil && r.Header.Get("HX-Request") == "true" {
		s.r.fragment(w, http.StatusOK, "feed", "feed_page", data)
		return
	}
	s.r.page(w, http.StatusOK, "feed", data)
}

func (s *Server) handleNewForm(w http.ResponseWriter, r *http.Request) {
	s.r.page(w, http.StatusOK, "post_form", formData{
		base: base{"New memory"}, Heading: "New memory", Action: "/new", Submit: "Save", Cancel: "/",
		Form: formValues{Date: time.Now().Format(posts.DateLayout)},
	})
}

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	form, ok := readForm(w, r)
	if !ok {
		return
	}
	in, err := posts.Clean(form.Caption, form.Location, form.Date, form.Tags)
	if err != nil {
		s.r.page(w, http.StatusUnprocessableEntity, "post_form", formData{
			base: base{"New memory"}, Heading: "New memory", Action: "/new", Submit: "Save", Cancel: "/",
			Error: err.Error(), Form: form,
		})
		return
	}
	id, err := posts.Create(r.Context(), s.db, in)
	if err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/p/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

func (s *Server) handlePost(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadPost(w, r)
	if !ok {
		return
	}
	s.r.page(w, http.StatusOK, "post", postData{
		base: base{"Memory"},
		Post: postView{Post: p, DateLong: parseDate(p.Date).Format("Monday, 2 January 2006 · 15:04")},
	})
}

func (s *Server) handleEditForm(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadPost(w, r)
	if !ok {
		return
	}
	s.r.page(w, http.StatusOK, "post_form", editForm(p, formValues{
		Caption: p.Caption, Location: p.Location, Date: p.Date, Tags: strings.Join(p.Tags, ", "),
	}, ""))
}

func (s *Server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := postID(w, r)
	if !ok {
		return
	}
	form, ok := readForm(w, r)
	if !ok {
		return
	}
	in, err := posts.Clean(form.Caption, form.Location, form.Date, form.Tags)
	if err != nil {
		s.r.page(w, http.StatusUnprocessableEntity, "post_form", editForm(posts.Post{ID: id}, form, err.Error()))
		return
	}
	if err := posts.Update(r.Context(), s.db, id, in); err != nil {
		s.postError(w, err)
		return
	}
	http.Redirect(w, r, "/p/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := postID(w, r)
	if !ok {
		return
	}
	if err := posts.Delete(r.Context(), s.db, id); err != nil {
		s.postError(w, err)
		return
	}
	auth.Redirect(w, r, "/")
}

func editForm(p posts.Post, form formValues, errMsg string) formData {
	url := "/p/" + strconv.FormatInt(p.ID, 10)
	return formData{
		base: base{"Edit memory"}, Heading: "Edit memory", Action: url, Submit: "Save", Cancel: url,
		Error: errMsg, Form: form,
	}
}

func readForm(w http.ResponseWriter, r *http.Request) (formValues, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return formValues{}, false
	}
	return formValues{
		Caption:  r.PostFormValue("caption"),
		Location: r.PostFormValue("location"),
		Date:     r.PostFormValue("date"),
		Tags:     r.PostFormValue("tags"),
	}, true
}

func postID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return 0, false
	}
	return id, true
}

func (s *Server) loadPost(w http.ResponseWriter, r *http.Request) (posts.Post, bool) {
	id, ok := postID(w, r)
	if !ok {
		return posts.Post{}, false
	}
	p, err := posts.Get(r.Context(), s.db, id)
	if err != nil {
		s.postError(w, err)
		return p, false
	}
	return p, true
}

func (s *Server) postError(w http.ResponseWriter, err error) {
	if errors.Is(err, posts.ErrNotFound) {
		http.Error(w, "Not found", http.StatusNotFound)
		return
	}
	serverError(w, err)
}
