# Orca

A private, self-hosted, single-user photo journal: a feed of posts, each with photos, a caption, a
location, a date and tags. Written in Go as one static binary, with server-rendered pages and
[htmx](https://htmx.org). No Node, no npm.

A photo-first feed, an archive grid, search, favourites, tags, a bulk importer, and an installable app.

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

## Using it

- **Home** is the feed: photos edge to edge (swipe through a memory's photos), grouped by month. The
  circles at the top are *All*, *Favourites* and your busiest tags, each showing its newest photo.
  Tap the heart to favourite a memory, and the pencil to edit it.
- **Search** finds words in captions, places and tags, and lists every month and tag.
- **New memory** takes photos (with previews you can remove), a caption, a place, a date and tags.
- **Archive** shows every memory as a grid, with totals, search, a month picker and a Feed/Grid switch.
- **Account** shows your totals and logs you out. On a computer the tabs become a column on the left,
  and a column on the right lists months and tags.

The interface follows the system's light or dark setting. Inter and Instrument Serif are bundled and
served from the binary (SIL Open Font License; see `web/static/fonts/LICENSE.txt`).

## Deploying

Orca is one process plus a data directory (`photos.db` and `uploads/`). Put it behind HTTPS and set
`COOKIE_SECURE=true`; the session cookie and the service worker both need it.

### Docker Compose

```sh
cp .env.example .env     # set APP_PASSWORD and SESSION_SECRET (openssl rand -base64 32)
docker compose up -d --build
```

Orca is at <http://localhost:3000>, and reachable from other devices on your network. Your memories
live in the `orca-data` volume, so they survive rebuilds and restarts. To keep it private to this
machine (behind an HTTPS proxy, say), add `ORCA_BIND=127.0.0.1` to `.env`; `ORCA_PORT` changes the port.

The container runs as an unprivileged user with a read-only filesystem and no extra capabilities.
Import a folder of photos with the `import` service, which isn't part of the normal stack:

```sh
PHOTOS_DIR=~/Pictures/2019 docker compose run --rm import -dry-run /in
PHOTOS_DIR=~/Pictures/2019 docker compose run --rm import -tags "trip, 2019" /in
```

Back up with `docker run --rm -v orca_orca-data:/data -v "$PWD":/out alpine tar czf /out/orca-backup.tgz -C /data .`
after stopping Orca (`docker compose stop`), so the database is consistent. To update: `git pull`, then
`docker compose up -d --build`.

### Docker (without Compose)

```sh
docker build -t orca .
docker run -d --name orca --restart unless-stopped -p 127.0.0.1:3000:3000 \
  -v orca-data:/data \
  -e APP_USERNAME=me -e APP_PASSWORD='a long passphrase' \
  -e SESSION_SECRET="$(openssl rand -base64 32)" -e COOKIE_SECURE=true \
  orca
```

The image is about 36 MB, runs as an unprivileged user and keeps everything under `/data`. The
importer is in it too: `docker run --rm -v orca-data:/data -v ~/Pictures:/in:ro --entrypoint /orca-import orca /in`.

### systemd

Copy `bin/orca` to `/usr/local/bin`, put the settings from `.env.example` in `/etc/orca.env`
(`chmod 600`), and create `/etc/systemd/system/orca.service`:

```ini
[Unit]
Description=Orca photo memories
After=network.target

[Service]
User=orca
WorkingDirectory=/var/lib/orca
EnvironmentFile=/etc/orca.env
ExecStart=/usr/local/bin/orca
Restart=on-failure
NoNewPrivileges=true
ProtectSystem=strict
ReadWritePaths=/var/lib/orca
PrivateTmp=true

[Install]
WantedBy=multi-user.target
```

Data then lives in `/var/lib/orca/data` (the default `./data`, relative to `WorkingDirectory`).

### HTTPS reverse proxy

With [Caddy](https://caddyserver.com) this is the whole config, and it gets the certificate for you:

```
orca.example.com {
    reverse_proxy 127.0.0.1:3000
}
```

Whatever proxy you use must **pass the original `Host` header** (nginx: `proxy_set_header Host $host;`).
Orca rejects cross-site form posts by comparing the browser's `Origin` with `Host`, so a proxy that
rewrites `Host` makes every login and save fail with 403. Also raise the proxy's request-size limit
to match `MAX_UPLOAD_MB` (nginx: `client_max_body_size 300m;`).

### Backups

Back up the data directory and your settings. Don't just copy `photos.db` while Orca is running (recent
writes may still be in its `-wal` file); take a consistent snapshot instead:

```sh
sqlite3 data/photos.db ".backup 'photos-backup.db'"
rsync -a data/uploads/ backup/uploads/
```

## Install it on your phone

Open the site over HTTPS and use *Add to Home Screen* (Safari) or *Install app* (Chrome). It then
opens full-screen. A service worker caches the app's own files and every photo you view (up to 400),
so the feed loads quickly; pages are never cached, and the photo cache is emptied when you log out.
Offline you get a short "You're offline" page rather than your memories.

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
internal/server/     routes, middleware, template rendering, one file per page area
web/                 templates, styles, fonts and scripts (embedded into the binary)
tools/               genicons.go, which redraws the app icons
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

- Every route except `/login`, `/static/*` and `/sw.js` requires a session; photos are served through guarded routes only.
- The session cookie is HttpOnly, SameSite=Lax and HMAC-signed. Set `COOKIE_SECURE=true` behind HTTPS.
- Cross-site POSTs are rejected (Go's `http.CrossOriginProtection`), and a strict CSP is sent (no inline script or style).

## Limits

- One user, set in the environment. There is no sharing and no sign-up.
- Photos have no alt text, and posts can't be reordered or have photos reordered after upload.
- Offline use is limited to the app shell and photos you've already opened.
