# Orca

A private, self-hosted, single-user photo journal: a feed of posts, each with photos, a caption, a
location, a date and tags. Written in Go as one static binary, with server-rendered pages and
[htmx](https://htmx.org). No Node, no npm.

> Work in progress. So far: login, posts with photos, a feed, tags, search and a bulk importer. See the roadmap below.

## Run it

```sh
cp .env.example .env
# edit .env: set APP_PASSWORD, and SESSION_SECRET (openssl rand -base64 32)
make dev          # http://localhost:3000, reloads templates/CSS on refresh
```

Build static binaries (templates and assets are embedded, so `orca` runs from anywhere with just a `.env`):

```sh
make build        # bin/orca (the server) and bin/orca-import
./bin/orca
```

Other commands: `make test`, `make vet`. Flags: `-dev` (read `./web` from disk), `-env path/to/.env`.

## Layout

```
cmd/orca/            server entrypoint
cmd/orca-import/     bulk import of a folder of photos
internal/config/     .env loader + validation
internal/db/         SQLite (pure Go, WAL) + embedded migrations
internal/auth/       signed session cookie, login guard
internal/posts/      posts, photos and tags: queries, validation, keyset pagination
internal/photos/     image processing, EXIF, file storage
internal/importer/   folder import: grouping, dates, de-duplication
internal/server/     routes, middleware, template rendering
web/                 templates and static assets (embedded into the binary)
```

## Photos

- Pick photos on the new-post page. The browser shrinks them to 2000 px / JPEG 80% before uploading
  (unless `KEEP_ORIGINALS=true`, which uploads and keeps the untouched original too) and shows
  upload progress. Without JavaScript the form still works; the server does the resizing.
- The server re-encodes every photo (upright, EXIF stripped) into a display size and a thumbnail
  under `UPLOADS_DIR`, and reads the capture time and GPS from EXIF first.
- A post with no date entered takes its date from its first photo's capture time, otherwise now.
- GPS is stored only when "Keep the photos' GPS location" is ticked (default from
  `STORE_GPS_DEFAULT`); the served files never contain EXIF either way.
- Supported formats: JPEG, PNG, GIF, WebP. HEIC isn't decoded by Go; iPhones convert it to JPEG
  when choosing photos in Safari, and browsers that can decode it resize it to JPEG first.
- Images over 64 megapixels are refused.

## Importing a folder of photos

```sh
./bin/orca-import -dry-run ~/Pictures/2019     # see what would happen
./bin/orca-import -tags "trip, 2019" ~/Pictures/2019
```

- Walks the folder recursively (skipping hidden files and folders) for JPEG, PNG, GIF and WebP.
- Makes one post per calendar day, dated from the photos' EXIF capture time, or the file's
  modification time when there is none. Posts have no caption; add one later by editing.
- Skips files it has imported before (matched by content, not name), and identical copies within the
  folder, so it is safe to run again after adding more photos. Run it while the server is up or down.
- Uses the same settings as the server: `KEEP_ORIGINALS`, `THUMB_SIZE`, `DB_PATH`, `UPLOADS_DIR`.
  GPS follows `STORE_GPS_DEFAULT`; pass `-gps` or `-gps=false` to override it.
- Exits non-zero if any file couldn't be imported (for example a corrupt image). The rest are still
  imported, and the message says which were skipped.

## Search and filters

- The box on the feed searches captions, locations and tags (SQLite FTS5). Every word matches as a
  prefix and all words must match, so `sun lis` finds "Sunset in Lisbon". What you type is reduced
  to plain words first, so quotes, `OR`, `*` and parentheses can't break the query.
- Tags are links to `/tag/<name>`. A tag page can be searched and narrowed by month too.
- The month picker lists the months that have matching posts, with counts.
- The search index is kept in step with posts by database triggers, and is built for existing posts
  when the migration first runs.

## Security notes

- Every route except `/login` and `/static/*` requires a session; photos will be served through guarded routes only.
- The session cookie is HttpOnly, SameSite=Lax and HMAC-signed. Set `COOKIE_SECURE=true` behind HTTPS.
- Cross-site POSTs are rejected (Go's `http.CrossOriginProtection`), and a strict CSP is sent (no inline script or style).

## Roadmap

1. Skeleton and auth (done)
2. Posts without photos (done)
3. Photos: upload, thumbnails, EXIF, lightbox (done)
4. Search and tag filters (done)
5. Import tool (done)
6. PWA and polish
