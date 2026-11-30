# Orca

A private, self-hosted, single-user photo journal: a feed of memories, each with photos, a caption, a
location, a date and tags. Written in Go as one static binary, with server-rendered pages and
[htmx](https://htmx.org). No Node, no npm.

One page: search, and your memories as a feed or a grid. Plus favourites, tags, a bulk importer and
an installable app.

## Run it

```sh
make dev          # http://localhost:3000, reloads templates/CSS on refresh
```

The first visit asks for a username and password and creates the library. There is nothing to
configure beforehand: no `.env`, no environment variables. Everything else is on the **Settings**
page (the sliders icon in the header).

Video needs `ffmpeg` and `ffprobe` on the `PATH` (`brew install ffmpeg`, `apt install ffmpeg`; the Docker
image has them). Without them photos work as usual and a video upload says that ffmpeg is missing.

Build static binaries (templates and assets are embedded, so `orca` runs from anywhere):

```sh
make build        # bin/orca (the server) and bin/orca-import
./bin/orca
```

Other commands: `make test`, `make vet`. Flags: `-data` (data folder, default `./data`), `-addr`
(listen address, default `:3000`), `-dev` (read `./web` from disk).

## Using it

Everything is on one page.

- The **search box** finds words in captions, places and tags. A tag under a memory searches for itself.
- The **Feed | Grid** switch changes the layout (the feed is the default). The grid draws the first
  memory of a busy month large. Both group memories by month and keep scrolling as you go.
- Click a memory to open it: all its photos, the caption, tags, the heart, Edit and Delete.
- **New memory** takes photos and videos (with previews you can remove), a caption, a place, a date
  and tags. Memories and the form open in a dialog, so you never leave the page.
- **Settings** has your account (username and password) and the preferences: keeping photo
  originals, thumbnail size, upload limit, how long a sign-in lasts, home-network-only access and
  reverse-proxy trust. Changes apply straight away.
- **Videos** (MP4, MOV, WebM or MKV, up to 30 minutes) are converted on the server with
  [ffmpeg](https://ffmpeg.org) to H.264/AAC MP4 at up to 1080p, so they play in every browser,
  including iPhone HEVC clips. Converting takes a while, so the form shows "Processing…" after the
  upload. The poster frame is taken for you. Originals of videos are not kept.

The interface follows the system's light or dark setting. Inter and Instrument Serif are bundled and
served from the binary (SIL Open Font License; see `web/static/fonts/LICENSE.txt`).

## Encryption

The database (captions, places, tags, dates, GPS) is encrypted on disk with AES-256-XTS, using the
pure-Go [ncruces SQLite driver](https://github.com/ncruces/go-sqlite3), so builds stay static.

- Your password is never stored. PBKDF2-HMAC-SHA256 (600,000 rounds, random salt) turns it into a
  verifier, which is stored, and a key that unwraps the random database key (AES-256-GCM). Both live in
  `data/orca.key`, which reveals nothing but your username.
- **After every restart Orca is locked**: the database stays closed until you sign in once, because
  your password is what decrypts it. The sign-in page says so. Devices that were already signed in
  carry on once anyone has signed in.
- **There is no password reset.** If you forget the password, the memories can't be recovered.
  Changing it on the Settings page re-wraps the key instantly and signs out every other device.
- Keep `orca.key` with `orca.db`: one is useless without the other, so back up the whole data folder.
- Photos and videos in `data/uploads/` are **not** encrypted (they are plain JPEG/MP4 files without
  EXIF). Use disk encryption (FileVault, LUKS) if those need protecting too.
- Libraries from before encryption are converted on first run: setup finds `data/photos.db`, encrypts
  it into `data/orca.db` with the password you choose, checks it, and deletes the unencrypted file.
  Deleting doesn't scrub the old blocks from the disk; disk encryption covers that too.

## Deploying

Orca is one process plus a data folder (`orca.db`, `orca.key`, `settings.json` and `uploads/`). Serve
it over HTTPS for anything beyond your own Wi-Fi; the session cookie becomes Secure automatically on
HTTPS, and the service worker needs it.

### Docker Compose

```sh
docker compose up -d --build
```

Open <http://localhost:3000> and set up your account. Orca is reachable from other devices on your home
network, and only answers private addresses ("Home network only" in Settings, on by default): a
request from the public internet gets 403 even if your router forwards a port to it. Your memories
live in the `orca-data` volume, so they survive rebuilds and restarts. To keep it private to this
machine (behind an HTTPS proxy, say), change the port mapping in `compose.yaml` to
`"127.0.0.1:3000:3000"`.

After a restart (including `docker compose up` after an update), open Orca and sign in to unlock it.

The container runs as an unprivileged user with a read-only filesystem and no extra capabilities.
Import a folder of photos with the `import` service, which isn't part of the normal stack:

```sh
PHOTOS_DIR=~/Pictures/2019 docker compose run --rm import -dry-run /in
PHOTOS_DIR=~/Pictures/2019 docker compose run --rm import -tags "trip, 2019" /in
```

It asks for your Orca password, since it has to unlock the library.

Back up with `docker run --rm -v orca_orca-data:/data -v "$PWD":/out alpine tar czf /out/orca-backup.tgz -C /data .`
after stopping Orca (`docker compose stop`), so the database is consistent. To update: `git pull`, then
`docker compose up -d --build`.

### Docker (without Compose)

```sh
docker build -t orca .
docker run -d --name orca --restart unless-stopped -p 127.0.0.1:3000:3000 -v orca-data:/data orca
```

The image is Alpine plus ffmpeg, runs as an unprivileged user and keeps everything under `/data`. The
importer is in it too: `docker run --rm -it -v orca-data:/data -v ~/Pictures:/in:ro --entrypoint /orca-import orca -data /data /in`.

### systemd

Copy `bin/orca` to `/usr/local/bin` and create `/etc/systemd/system/orca.service`:

```ini
[Unit]
Description=Orca photo memories
After=network.target

[Service]
User=orca
WorkingDirectory=/var/lib/orca
ExecStart=/usr/local/bin/orca -data /var/lib/orca/data
Restart=on-failure
NoNewPrivileges=true
ProtectSystem=strict
ReadWritePaths=/var/lib/orca
PrivateTmp=true

[Install]
WantedBy=multi-user.target
```

Then open Orca in a browser to set it up, and again after each reboot to unlock it.

### HTTPS reverse proxy

With [Caddy](https://caddyserver.com) this is the whole config, and it gets the certificate for you:

```
orca.example.com {
    reverse_proxy 127.0.0.1:3000
}
```

Turn on **Behind a reverse proxy** in Settings so the sign-in lockout (below) tells visitors apart by
the `X-Forwarded-For` address your proxy adds, and Orca sees from `X-Forwarded-Proto` that visitors
are on HTTPS (for the Secure cookie and HSTS). Caddy sends both by default; nginx needs
`proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;` and
`proxy_set_header X-Forwarded-Proto $scheme;`. Leave it off if Orca is also reachable without the proxy.

Whatever proxy you use must **pass the original `Host` header** (nginx: `proxy_set_header Host $host;`).
Orca rejects cross-site form posts by comparing the browser's `Origin` with `Host`, so a proxy that
rewrites `Host` makes every login and save fail with 403. Also raise the proxy's request-size limit
to match the upload limit in Settings (nginx: `client_max_body_size 300m;`).

### Backups

Back up the whole data folder, `orca.key` included: the database can't be opened without it. Stop
Orca first (recent writes may still be in the `-wal` file), then copy the folder:

```sh
rsync -a data/ backup/
```

The backup stays encrypted and needs your password, so a copy on an external disk or in the cloud
reveals nothing but your username (and the photo files themselves).

## Install it on your phone

Open the site over HTTPS and use *Add to Home Screen* (Safari) or *Install app* (Chrome). It then
opens full-screen. A service worker caches the app's own files and every photo you view (up to 400),
so the feed loads quickly; pages are never cached, and the photo cache is emptied when you log out.
Offline you get a short "You're offline" page rather than your memories.

## Layout

```
cmd/orca/            server entrypoint
cmd/orca-import/     bulk import of a folder of photos
internal/config/     data-folder layout, settings.json
internal/vault/      login and wrapped database key (PBKDF2, AES-GCM)
internal/library/    first-run setup (and conversion), unlocking
internal/db/         encrypted SQLite (pure Go, AES-XTS, WAL) + embedded migrations
internal/auth/       signed session cookie
internal/posts/      posts, photos and tags: queries, validation, keyset pagination
internal/photos/     image processing, EXIF, file storage
internal/importer/   folder import: grouping, dates, de-duplication
internal/server/     routes, middleware, template rendering, one file per page area
web/                 templates, styles, fonts and scripts (embedded into the binary)
tools/               genicons.go, which redraws the app icons
```

## Photos

- Pick photos on the new-post page. The browser shrinks them to 2000 px / JPEG 80% before uploading
  (unless **Keep originals** is on in Settings, which uploads and keeps the untouched original too) and shows
  upload progress. Without JavaScript the form still works; the server does the resizing.
- The server re-encodes every photo (upright, EXIF stripped) into a display size and a thumbnail
  under `data/uploads`, and reads the capture time and GPS from EXIF first.
- A post with no date entered takes its date from its first photo's capture time, otherwise now.
- The capture time and GPS location are kept with each photo in the database; the served files never
  contain EXIF.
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
- Asks for your Orca password to unlock the library (or reads it from standard input when piped).
  Uses the server's data folder (`-data`, default `./data`) and its settings (keep originals,
  thumbnail size).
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

- Every route except `/setup` (only until the library exists), `/login`, `/static/*` and `/sw.js`
  requires a session; photos are served through guarded routes only.
- Passwords need at least 10 characters. Setup runs once: afterwards `/setup` sends you to sign in
  and can't replace the library. Until then, anyone on your network who opens Orca first could claim
  it, so set it up right after starting it.
- Sign-in is rate limited: 8 wrong passwords from one visitor, or 100 from everyone, within 15 minutes
  blocks further attempts until the oldest one ages out. While blocked, even the right password is
  refused. Wrong current passwords on the Settings page count too. Failed and blocked attempts are
  logged with the visitor's address. At most two passwords are checked at once, so a burst of
  attempts can't tie up every CPU with PBKDF2.
- The session cookie is HttpOnly, SameSite=Lax and HMAC-signed, and over HTTPS it is named
  `__Host-sid`, which browsers only accept when it is Secure and unscoped. The signing key is derived
  from the database key and your credentials, so it exists only in memory once Orca is unlocked, and
  changing the username or password signs every other device out. HTTPS visits also get HSTS.
- Cross-site POSTs are rejected (Go's `http.CrossOriginProtection`), and a strict CSP is sent (no inline
  script or style), along with `X-Frame-Options`, COOP/CORP and a Permissions-Policy that switches off
  camera, microphone and location.
- Pages are sent `Cache-Control: no-store`, so memories aren't left in the browser's disk cache; the
  service worker never caches HTML and clears its photo cache on sign-out.
- Uploads are limited in size (the upload limit in Settings), in photos per save (40) and in how many are decoded at
  once (2), and images over 64 megapixels are refused. Stored files are re-encoded, which strips EXIF.
- The server has read, write and header-size limits, the data directory is created readable only by
  its owner (`0700`), `orca.key` and `settings.json` are `0600`, and the container runs unprivileged,
  read-only and with no capabilities.

## Limits

- One user, created on first run. There is no sharing and no sign-up.
- Photos have no alt text, and posts can't be reordered or have photos reordered after upload.
- Offline use is limited to the app shell and photos you've already opened.
