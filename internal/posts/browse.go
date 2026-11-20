package posts

import (
	"context"
	"database/sql"
	"errors"
)

// Stats are the library totals shown on the account page and the right-hand column.
type Stats struct {
	Memories  int
	Photos    int
	Years     int    // calendar years that have at least one memory
	Since     string // date of the oldest memory, "" when there are none
	Favorites int    // memories marked as favourites
	// The newest photo, used as the cover of the "All" circle. CoverID is 0 when there are no photos.
	CoverID   int64
	CoverFile string
}

func GetStats(ctx context.Context, db *sql.DB) (Stats, error) {
	var s Stats
	err := db.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM posts),
		(SELECT COUNT(*) FROM photos),
		(SELECT COUNT(DISTINCT substr(date, 1, 4)) FROM posts),
		(SELECT COALESCE(MIN(date), '') FROM posts),
		(SELECT COUNT(*) FROM posts WHERE favorite = 1)`).Scan(&s.Memories, &s.Photos, &s.Years, &s.Since, &s.Favorites)
	if err != nil {
		return s, err
	}
	err = db.QueryRowContext(ctx, `SELECT ph.id, ph.file FROM photos ph JOIN posts p ON p.id = ph.post_id
		ORDER BY p.date DESC, p.id DESC, ph.position, ph.id LIMIT 1`).Scan(&s.CoverID, &s.CoverFile)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return s, err
}

// TagCount is a tag with the number of memories using it and the newest photo among them.
type TagCount struct {
	Name      string
	Count     int
	CoverID   int64 // 0 when none of its memories has a photo
	CoverFile string
}

// Tags returns the most used tags, busiest first; limit <= 0 means all of them.
func Tags(ctx context.Context, db *sql.DB, limit int) ([]TagCount, error) {
	if limit <= 0 {
		limit = -1 // SQLite: a negative LIMIT means no limit
	}
	rows, err := db.QueryContext(ctx, `SELECT name, n, cover, COALESCE((SELECT file FROM photos WHERE id = cover), '') FROM (
			SELECT t.name AS name, COUNT(*) AS n,
				COALESCE((SELECT ph.id FROM post_tags x
					JOIN posts p ON p.id = x.post_id
					JOIN photos ph ON ph.post_id = p.id
					WHERE x.tag_id = t.id
					ORDER BY p.date DESC, p.id DESC, ph.position, ph.id LIMIT 1), 0) AS cover
			FROM tags t JOIN post_tags pt ON pt.tag_id = t.id GROUP BY t.id
		) ORDER BY n DESC, name LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TagCount
	for rows.Next() {
		var t TagCount
		if err := rows.Scan(&t.Name, &t.Count, &t.CoverID, &t.CoverFile); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
