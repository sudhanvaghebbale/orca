// Package posts is Orca's data layer for posts and their tags.
package posts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
)

var (
	ErrNotFound  = errors.New("post not found")
	ErrEmptyPost = errors.New("Add a caption or at least one photo.")
)

// DateLayout is the shape stored in posts.date: a naive local time, like <input type=datetime-local>.
const DateLayout = "2006-01-02T15:04"

const (
	maxCaption  = 5000
	maxLocation = 200
	maxTagLen   = 40
	maxTags     = 20
)

type Post struct {
	ID       int64
	Caption  string
	Location string
	Date     string
	Tags     []string
	Photos   []Photo
	Favorite bool
}

// Photo is a stored photo. File is the base name the files on disk share (see package photos).
type Photo struct {
	ID          int64
	File        string
	Width       int
	Height      int
	TakenAt     string // empty when unknown
	Lat, Lon    *float64
	HasOriginal bool
}

// NewPhoto is a photo ready to be attached to a post.
type NewPhoto struct {
	File        string
	Width       int
	Height      int
	TakenAt     string
	Lat, Lon    *float64
	HasOriginal bool
	SourceHash  string // content hash of an imported file, so a re-import skips it; empty for uploads
}

type Input struct {
	Caption  string
	Location string
	Date     string
	Tags     []string
}

// Clean validates raw form values and returns normalized input. The error text is meant for the user.
// An empty date is allowed when dateOptional is set; Create then falls back to the first photo's
// capture time, or now.
func Clean(caption, location, date, tags string, dateOptional bool) (Input, error) {
	in := Input{
		Caption:  strings.TrimSpace(caption),
		Location: strings.TrimSpace(location),
		Tags:     ParseTags(tags),
	}
	switch {
	case len(in.Caption) > maxCaption:
		return in, fmt.Errorf("The caption is too long (max %d characters).", maxCaption)
	case len(in.Location) > maxLocation:
		return in, fmt.Errorf("The location is too long (max %d characters).", maxLocation)
	}

	if date == "" && dateOptional {
		return in, nil
	}
	// Browsers may send seconds when a step is set; keep minute precision either way.
	t, err := time.Parse(DateLayout, date)
	if err != nil {
		t, err = time.Parse("2006-01-02T15:04:05", date)
	}
	if err != nil {
		return in, errors.New("Pick a valid date and time.")
	}
	in.Date = t.Format(DateLayout)
	return in, nil
}

// ParseTags splits on commas and whitespace, drops a leading '#', lowercases, de-duplicates and
// caps the count and length, so "Road-Trip, #road-trip  beach" becomes [road-trip beach].
func ParseTags(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r' }) {
		f = strings.ToLower(strings.TrimLeft(f, "#"))
		if f == "" || seen[f] {
			continue
		}
		if len(f) > maxTagLen {
			f = f[:maxTagLen]
		}
		seen[f] = true
		out = append(out, f)
		if len(out) == maxTags {
			break
		}
	}
	return out
}

// Create inserts a post with its photos. A post needs a caption or at least one photo.
func Create(ctx context.Context, db *sql.DB, in Input, add []NewPhoto) (int64, error) {
	if in.Caption == "" && len(add) == 0 {
		return 0, ErrEmptyPost
	}
	if in.Date == "" {
		in.Date = time.Now().Format(DateLayout)
		for _, ph := range add {
			if ph.TakenAt != "" {
				in.Date = ph.TakenAt
				break
			}
		}
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `INSERT INTO posts (caption, location, date) VALUES (?, ?, ?)`, in.Caption, in.Location, in.Date)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if err := insertPhotos(ctx, tx, id, add); err != nil {
		return 0, err
	}
	if err := setTags(ctx, tx, id, in.Tags); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// Update changes a post, removes the photos in removeIDs (ignoring ids that belong to other
// posts) and appends add. It returns the file base names of removed photos so the caller can
// delete them from disk once the transaction has committed.
func Update(ctx context.Context, db *sql.DB, id int64, in Input, removeIDs []int64, add []NewPhoto) (removed []string, err error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `UPDATE posts SET caption = ?, location = ?, date = ?,
		updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now') WHERE id = ?`, in.Caption, in.Location, in.Date, id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}

	if len(removeIDs) > 0 {
		args := []any{id}
		for _, rid := range removeIDs {
			args = append(args, rid)
		}
		marks := placeholders(len(removeIDs))
		rows, err := tx.QueryContext(ctx, `SELECT file FROM photos WHERE post_id = ? AND id IN (`+marks+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var f string
			if err := rows.Scan(&f); err != nil {
				rows.Close()
				return nil, err
			}
			removed = append(removed, f)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM photos WHERE post_id = ? AND id IN (`+marks+`)`, args...); err != nil {
			return nil, err
		}
	}

	if err := insertPhotos(ctx, tx, id, add); err != nil {
		return nil, err
	}
	if in.Caption == "" {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM photos WHERE post_id = ?`, id).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, ErrEmptyPost
		}
	}
	if err := setTags(ctx, tx, id, in.Tags); err != nil {
		return nil, err
	}
	return removed, tx.Commit()
}

// Delete removes a post and returns the file base names of its photos for the caller to delete.
// SetFavorite marks or unmarks a memory as a favourite. It leaves the memory's other details alone.
func SetFavorite(ctx context.Context, db *sql.DB, id int64, on bool) error {
	res, err := db.ExecContext(ctx, `UPDATE posts SET favorite = ? WHERE id = ?`, on, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func Delete(ctx context.Context, db *sql.DB, id int64) (files []string, err error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `SELECT file FROM photos WHERE post_id = ?`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			rows.Close()
			return nil, err
		}
		files = append(files, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	res, err := tx.ExecContext(ctx, `DELETE FROM posts WHERE id = ?`, id) // photos and post_tags cascade
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	if err := pruneTags(ctx, tx); err != nil {
		return nil, err
	}
	return files, tx.Commit()
}

func insertPhotos(ctx context.Context, tx *sql.Tx, postID int64, add []NewPhoto) error {
	if len(add) == 0 {
		return nil
	}
	var pos int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(position) + 1, 0) FROM photos WHERE post_id = ?`, postID).Scan(&pos); err != nil {
		return err
	}
	for i, ph := range add {
		// Unknown values are NULL, not empty strings (source_hash is UNIQUE, and NULLs never collide).
		var takenAt, hash any
		if ph.TakenAt != "" {
			takenAt = ph.TakenAt
		}
		if ph.SourceHash != "" {
			hash = ph.SourceHash
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO photos (post_id, position, file, width, height, taken_at, lat, lon, has_original, source_hash)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			postID, pos+i, ph.File, ph.Width, ph.Height, takenAt, ph.Lat, ph.Lon, ph.HasOriginal, hash); err != nil {
			return err
		}
	}
	return nil
}

func placeholders(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

// setTags replaces a post's tags, then drops tags no post uses any more so tag lists stay clean.
func setTags(ctx context.Context, tx *sql.Tx, postID int64, tags []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM post_tags WHERE post_id = ?`, postID); err != nil {
		return err
	}
	for _, name := range tags {
		if _, err := tx.ExecContext(ctx, `INSERT INTO tags (name) VALUES (?) ON CONFLICT (name) DO NOTHING`, name); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO post_tags (post_id, tag_id) SELECT ?, id FROM tags WHERE name = ?`, postID, name); err != nil {
			return err
		}
	}
	return pruneTags(ctx, tx)
}

func pruneTags(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM tags WHERE id NOT IN (SELECT tag_id FROM post_tags)`)
	return err
}

// Tags are aggregated in the same query as the posts; names never contain commas (ParseTags
// splits on them), so a comma is a safe separator.
const selectPost = `SELECT p.id, p.caption, p.location, p.date,
	COALESCE((SELECT group_concat(name, ',') FROM
		(SELECT t.name FROM post_tags pt JOIN tags t ON t.id = pt.tag_id WHERE pt.post_id = p.id ORDER BY t.name)), ''),
	p.favorite
FROM posts p`

type scanner interface{ Scan(dest ...any) error }

func scanPost(row scanner) (Post, error) {
	var p Post
	var tags string
	if err := row.Scan(&p.ID, &p.Caption, &p.Location, &p.Date, &tags, &p.Favorite); err != nil {
		return p, err
	}
	if tags != "" {
		p.Tags = strings.Split(tags, ",")
	}
	return p, nil
}

func Get(ctx context.Context, db *sql.DB, id int64) (Post, error) {
	p, err := scanPost(db.QueryRowContext(ctx, selectPost+` WHERE p.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	one := []Post{p}
	if err := attachPhotos(ctx, db, one); err != nil {
		return p, err
	}
	return one[0], nil
}

// PhotoImported reports whether a file with this content hash was already imported.
func PhotoImported(ctx context.Context, db *sql.DB, hash string) (bool, error) {
	var n int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM photos WHERE source_hash = ?`, hash).Scan(&n)
	return n > 0, err
}

const photoCols = `id, file, width, height, taken_at, lat, lon, has_original`

// scanPhoto reads photoCols; lead receives any columns selected before them.
func scanPhoto(row scanner, lead ...any) (Photo, error) {
	var ph Photo
	var takenAt sql.NullString
	var lat, lon sql.NullFloat64
	dest := append(lead, &ph.ID, &ph.File, &ph.Width, &ph.Height, &takenAt, &lat, &lon, &ph.HasOriginal)
	if err := row.Scan(dest...); err != nil {
		return ph, err
	}
	ph.TakenAt = takenAt.String
	if lat.Valid && lon.Valid {
		ph.Lat, ph.Lon = &lat.Float64, &lon.Float64
	}
	return ph, nil
}

// GetPhoto looks up one photo, for serving its files.
func GetPhoto(ctx context.Context, db *sql.DB, id int64) (Photo, error) {
	ph, err := scanPhoto(db.QueryRowContext(ctx, `SELECT `+photoCols+` FROM photos WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return ph, ErrNotFound
	}
	return ph, err
}

// attachPhotos loads the photos of all given posts in one query.
func attachPhotos(ctx context.Context, db *sql.DB, list []Post) error {
	if len(list) == 0 {
		return nil
	}
	index := make(map[int64]int, len(list))
	args := make([]any, len(list))
	for i, p := range list {
		index[p.ID] = i
		args[i] = p.ID
	}
	rows, err := db.QueryContext(ctx, `SELECT post_id, `+photoCols+` FROM photos
		WHERE post_id IN (`+placeholders(len(list))+`) ORDER BY post_id, position, id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var postID int64
		ph, err := scanPhoto(rows, &postID)
		if err != nil {
			return err
		}
		list[index[postID]].Photos = append(list[index[postID]].Photos, ph)
	}
	return rows.Err()
}

// Cursor marks the last post of a page. Paging is keyset-based on (date, id), so it stays stable
// and fast while posts are added, and posts sharing a minute never repeat or vanish.
type Cursor struct {
	Date string
	ID   int64
}

func (c Cursor) String() string { return c.Date + "~" + strconv.FormatInt(c.ID, 10) }

func ParseCursor(s string) (Cursor, bool) {
	date, idStr, ok := strings.Cut(s, "~")
	if !ok {
		return Cursor{}, false
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if _, derr := time.Parse(DateLayout, date); err != nil || derr != nil {
		return Cursor{}, false
	}
	return Cursor{Date: date, ID: id}, true
}

// Filter narrows a listing. Every field is optional and they combine with AND.
type Filter struct {
	Query string // free text over caption, location and tags; each word matches as a prefix
	Tag   string // exact tag name
	Month string // "2026-11"
	// Favorites keeps only memories marked as favourites.
	Favorites bool
}

const maxQueryWords = 10

// matchQuery turns what a person typed into a safe FTS5 expression. Raw input can't go to MATCH:
// quotes, parentheses, AND/OR/NOT and a trailing "-" are all FTS5 syntax and would error or change
// the meaning. Splitting on anything that isn't a letter or digit leaves only plain words, each
// quoted and matched as a prefix, so "sun lis" finds "Sunset in Lisbon".
func matchQuery(q string) string {
	words := strings.FieldsFunc(q, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(words) > maxQueryWords {
		words = words[:maxQueryWords]
	}
	for i, w := range words {
		words[i] = `"` + w + `"*`
	}
	return strings.Join(words, " ")
}

// ValidMonth reports whether s looks like "2026-11".
func ValidMonth(s string) bool {
	_, err := time.Parse("2006-01", s)
	return err == nil && len(s) == 7
}

func (f Filter) where() (conds []string, args []any) {
	if m := matchQuery(f.Query); m != "" {
		conds = append(conds, `p.id IN (SELECT rowid FROM posts_fts WHERE posts_fts MATCH ?)`)
		args = append(args, m)
	}
	if f.Tag != "" {
		conds = append(conds, `p.id IN (SELECT pt.post_id FROM post_tags pt JOIN tags t ON t.id = pt.tag_id WHERE t.name = ?)`)
		args = append(args, f.Tag)
	}
	if f.Favorites {
		conds = append(conds, `p.favorite = 1`)
	}
	if f.Month != "" {
		if t, err := time.Parse("2006-01", f.Month); err == nil {
			// Dates are "2026-11-17T14:03", so a month is a plain string range.
			conds = append(conds, `p.date >= ? AND p.date < ?`)
			args = append(args, f.Month, t.AddDate(0, 1, 0).Format("2006-01"))
		} else {
			conds = append(conds, `0`) // an invalid month matches nothing rather than everything
		}
	}
	return conds, args
}

func whereSQL(conds []string) string {
	if len(conds) == 0 {
		return ""
	}
	return " WHERE (" + strings.Join(conds, ") AND (") + ")"
}

// List returns up to limit posts matching f, newest first, starting after the cursor (nil for the
// first page). next is nil when there are no more.
func List(ctx context.Context, db *sql.DB, f Filter, after *Cursor, limit int) (list []Post, next *Cursor, err error) {
	conds, args := f.where()
	if after != nil {
		conds = append(conds, `(p.date, p.id) < (?, ?)`)
		args = append(args, after.Date, after.ID)
	}
	query := selectPost + whereSQL(conds) + ` ORDER BY p.date DESC, p.id DESC LIMIT ?`
	args = append(args, limit+1) // one extra row tells us whether another page exists

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		p, err := scanPost(rows)
		if err != nil {
			return nil, nil, err
		}
		list = append(list, p)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if len(list) > limit {
		list = list[:limit]
		last := list[limit-1]
		next = &Cursor{Date: last.Date, ID: last.ID}
	}
	if err := attachPhotos(ctx, db, list); err != nil {
		return nil, nil, err
	}
	return list, next, nil
}

type MonthCount struct {
	Month string // "2026-11"
	Count int
}

// Months lists the months that have posts matching f's query and tag, newest first, for the
// month picker. f.Month is ignored: the picker shows the choices, not just the current one.
func Months(ctx context.Context, db *sql.DB, f Filter) ([]MonthCount, error) {
	f.Month = ""
	conds, args := f.where()
	rows, err := db.QueryContext(ctx, `SELECT substr(p.date, 1, 7) AS month, COUNT(*) FROM posts p`+whereSQL(conds)+
		` GROUP BY month ORDER BY month DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MonthCount
	for rows.Next() {
		var m MonthCount
		if err := rows.Scan(&m.Month, &m.Count); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
