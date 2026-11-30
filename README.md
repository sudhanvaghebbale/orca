# Orca

A private, self-hosted, single-user photo journal: a feed of memories, each with photos, a caption, a
location, a date and tags. Written in Go as one static binary, with server-rendered pages and
[htmx](https://htmx.org). No Node, no npm.

One page: search, and your memories as a feed or a grid. Plus favourites, tags, a bulk importer and
an installable app.

## Run it

```sh
cp .env.example .env
# edit .env: set APP_PASSWORD, and SESSION_SECRET (openssl rand -base64 32)
make dev          # http://localhost:3000, reloads templates/CSS on refresh
```

Video needs `ffmpeg` and `ffprobe` on the `PATH` (`brew install ffmpeg`, `apt install ffmpeg`; the Docker
image has them). Without them photos work as usual and a video upload says that ffmpeg is missing.

Build static binaries (templates and assets are embedded, so `orca` runs from anywhere with just a `.env`):

```sh
make build        # bin/orca (the server) and bin/orca-import
./bin/orca
```

Other commands: `make test`, `make vet`. Flags: `-dev` (read `./web` from disk), `-env path/to/.env`.

## Using it

Everything is on one page.

- The **search box** finds words in captions, places and tags. A tag under a memory searches for itself.
- The **Feed | Grid** switch changes the layout (the feed is the default). The grid draws the first
  memory of a busy month large. Both group memories by month and keep scrolling as you go.
- Click a memory to open it: all its photos, the caption, tags, the heart, Edit and Delete.
- **New memory** takes photos and videos (with previews you can remove), a caption, a place, a date
  and tags. Memories and the form open in a dialog, so you never leave the page.
- **Videos** (MP4, MOV, WebM or MKV, up to 30 minutes) are converted on the server with
  [ffmpeg](https://ffmpeg.org) to H.264/AAC MP4 at up to 1080p, so they play in every browser,
  including iPhone HEVC clips. Converting takes a while, so the form shows "Processing…" after the
  upload. The poster frame is taken for you. Originals of videos are not kept.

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

Orca is at <http://localhost:3000>, and reachable from other devices on your home network. It only
answers private addresses (`LAN_ONLY=true`, the default): a request from the public internet gets 403
even if your router forwards a port to it. Your memories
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

The image is Alpine plus ffmpeg, runs as an unprivileged user and keeps everything under `/data`. The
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

Set `TRUST_PROXY=true` so the sign-in lockout (below) tells visitors apart by the `X-Forwarded-For`
address your proxy adds; Caddy does this by default, and nginx needs
`proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;`. Don't set it if Orca is also reachable
without the proxy.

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
- Orca won't start with the example password or one under 10 characters, or with a `true`/`false`
  setting it can't read (so a typo in `COOKIE_SECURE` can't quietly turn the Secure flag off).
- Sign-in is rate limited: 8 wrong passwords from one visitor, or 100 from everyone, within 15 minutes
  blocks further attempts until the oldest one ages out. While blocked, even the right password is
  refused. Failed and blocked attempts are logged with the visitor's address.
- The session cookie is HttpOnly, SameSite=Lax and HMAC-signed, and over HTTPS it is named
  `__Host-sid`, which browsers only accept when it is Secure and unscoped. The signing key is derived
  from `SESSION_SECRET` and your credentials, so changing the password signs every device out.
  Set `COOKIE_SECURE=true` behind HTTPS; that also sends HSTS.
- Cross-site POSTs are rejected (Go's `http.CrossOriginProtection`), and a strict CSP is sent (no inline
  script or style), along with `X-Frame-Options`, COOP/CORP and a Permissions-Policy that switches off
  camera, microphone and location.
- Pages are sent `Cache-Control: no-store`, so memories aren't left in the browser's disk cache; the
  service worker never caches HTML and clears its photo cache on sign-out.
- Uploads are limited in size (`MAX_UPLOAD_MB`), in photos per save (40) and in how many are decoded at
  once (2), and images over 64 megapixels are refused. Stored files are re-encoded, which strips EXIF.
- The server has read, write and header-size limits, the data directory is created readable only by
  its owner (`0700`), and the container runs unprivileged, read-only and with no capabilities.

## Limits

- One user, set in the environment. There is no sharing and no sign-up.
- Photos have no alt text, and posts can't be reordered or have photos reordered after upload.
- Offline use is limited to the app shell and photos you've already opened.
