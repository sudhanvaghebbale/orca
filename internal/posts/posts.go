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
)

var ErrNotFound = errors.New("post not found")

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
}

type Input struct {
	Caption  string
	Location string
	Date     string
	Tags     []string
}

// Clean validates raw form values and returns normalized input. The error text is meant for the user.
func Clean(caption, location, date, tags string) (Input, error) {
	in := Input{
		Caption:  strings.TrimSpace(caption),
		Location: strings.TrimSpace(location),
		Tags:     ParseTags(tags),
	}
	switch {
	case in.Caption == "":
		return in, errors.New("Write something about this memory.")
	case len(in.Caption) > maxCaption:
		return in, fmt.Errorf("The caption is too long (max %d characters).", maxCaption)
	case len(in.Location) > maxLocation:
		return in, fmt.Errorf("The location is too long (max %d characters).", maxLocation)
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

func Create(ctx context.Context, db *sql.DB, in Input) (int64, error) {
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
	if err := setTags(ctx, tx, id, in.Tags); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func Update(ctx context.Context, db *sql.DB, id int64, in Input) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `UPDATE posts SET caption = ?, location = ?, date = ?,
		updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now') WHERE id = ?`, in.Caption, in.Location, in.Date, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if err := setTags(ctx, tx, id, in.Tags); err != nil {
		return err
	}
	return tx.Commit()
}

func Delete(ctx context.Context, db *sql.DB, id int64) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `DELETE FROM posts WHERE id = ?`, id) // post_tags cascade
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if err := pruneTags(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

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
		(SELECT t.name FROM post_tags pt JOIN tags t ON t.id = pt.tag_id WHERE pt.post_id = p.id ORDER BY t.name)), '')
FROM posts p`

type scanner interface{ Scan(dest ...any) error }

func scanPost(row scanner) (Post, error) {
	var p Post
	var tags string
	if err := row.Scan(&p.ID, &p.Caption, &p.Location, &p.Date, &tags); err != nil {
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
	return p, err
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

// List returns up to limit posts, newest first, starting after the cursor (nil for the first page).
// next is nil when there are no more.
func List(ctx context.Context, db *sql.DB, after *Cursor, limit int) (list []Post, next *Cursor, err error) {
	query, args := selectPost, []any{}
	if after != nil {
		query += ` WHERE (p.date, p.id) < (?, ?)`
		args = append(args, after.Date, after.ID)
	}
	query += ` ORDER BY p.date DESC, p.id DESC LIMIT ?`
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
	return list, next, nil
}
