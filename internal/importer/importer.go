// Package importer bulk-adds a folder of photos: one post per day, dated from EXIF (or the file's
// modification time), skipping files that were imported before.
package importer

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sudhanva/orca/internal/photos"
	"github.com/sudhanva/orca/internal/posts"
)

type Options struct {
	StoreGPS      bool
	KeepOriginals bool
	ThumbSize     int
	Tags          []string
	// DryRun reports what would be imported without importing it: no posts or photo files are
	// written. It doesn't decode the images, so files that turn out to be corrupt are only caught by a real run.
	DryRun bool
	Logf   func(format string, args ...any)
}

type Result struct {
	Posts      int
	Photos     int
	Duplicates int
	Failed     int
}

var imageExts = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true}

type candidate struct {
	path string
	hash string
	date string // posts.DateLayout: EXIF capture time, else the file's modification time
}

// Run imports every image under dir. Re-running over the same folder is safe: files whose content
// was imported before (or that appear twice in the folder) are skipped.
func Run(ctx context.Context, db *sql.DB, store *photos.Store, dir string, opt Options) (Result, error) {
	logf := opt.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	var res Result

	cands, err := scan(ctx, db, dir, &res, logf)
	if err != nil {
		return res, err
	}

	// One post per calendar day, oldest first.
	days := map[string][]candidate{}
	for _, c := range cands {
		days[c.date[:10]] = append(days[c.date[:10]], c)
	}
	keys := make([]string, 0, len(days))
	for k := range days {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, day := range keys {
		group := days[day]
		sort.Slice(group, func(i, j int) bool {
			if group[i].date != group[j].date {
				return group[i].date < group[j].date
			}
			return group[i].path < group[j].path
		})

		if opt.DryRun {
			logf("%s: would import %d photo(s)", day, len(group))
			res.Posts++
			res.Photos += len(group)
			continue
		}

		var added []posts.NewPhoto
		for _, c := range group {
			data, err := os.ReadFile(c.path)
			if err == nil {
				var saved photos.Saved
				if saved, err = store.Ingest(data, nil, opt.KeepOriginals, opt.ThumbSize); err == nil {
					np := posts.NewPhoto{
						File: saved.File, Width: saved.Width, Height: saved.Height,
						TakenAt: saved.Meta.TakenAt, HasOriginal: saved.HasOriginal, SourceHash: c.hash,
					}
					if opt.StoreGPS {
						np.Lat, np.Lon = saved.Meta.Lat, saved.Meta.Lon
					}
					added = append(added, np)
					continue
				}
			}
			logf("skipped %s: %v", c.path, err)
			res.Failed++
		}
		if len(added) == 0 {
			continue
		}

		if _, err := posts.Create(ctx, db, posts.Input{Date: group[0].date, Tags: opt.Tags}, added); err != nil {
			bases := make([]string, len(added))
			for i, a := range added {
				bases[i] = a.File
			}
			store.Remove(bases...)
			return res, fmt.Errorf("saving the post for %s: %w", day, err)
		}
		logf("%s: imported %d photo(s)", day, len(added))
		res.Posts++
		res.Photos += len(added)
	}
	return res, nil
}

// scan finds the importable images under dir, dropping duplicates, and works out each one's date.
func scan(ctx context.Context, db *sql.DB, dir string, res *Result, logf func(string, ...any)) ([]candidate, error) {
	var out []candidate
	seen := map[string]bool{}

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			if path != dir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") || !imageExts[strings.ToLower(filepath.Ext(d.Name()))] {
			return nil
		}

		data, err := os.ReadFile(path)
		if err != nil {
			logf("skipped %s: %v", path, err)
			res.Failed++
			return nil
		}
		sum := sha256.Sum256(data)
		hash := hex.EncodeToString(sum[:])
		if seen[hash] {
			res.Duplicates++
			return nil
		}
		seen[hash] = true
		if done, err := posts.PhotoImported(ctx, db, hash); err != nil {
			return err
		} else if done {
			res.Duplicates++
			return nil
		}

		date := photos.ReadMeta(data).TakenAt
		if date == "" {
			info, err := d.Info()
			if err != nil {
				logf("skipped %s: %v", path, err)
				res.Failed++
				return nil
			}
			date = info.ModTime().Format(posts.DateLayout)
		}
		out = append(out, candidate{path: path, hash: hash, date: date})
		return nil
	})
	return out, err
}
