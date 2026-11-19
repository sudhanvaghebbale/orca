# Orca

A private, self-hosted, single-user photo journal: a feed of posts, each with photos, a caption, a
location, a date and tags. Written in Go as one static binary, with server-rendered pages and
[htmx](https://htmx.org). No Node, no npm.

> Work in progress. So far: login, and text posts with a feed and tags. See the milestones below.

## Run it

```sh
cp .env.example .env
# edit .env: set APP_PASSWORD, and SESSION_SECRET (openssl rand -base64 32)
make dev          # http://localhost:3000, reloads templates/CSS on refresh
```

Build a single binary (templates and assets are embedded, so it runs from anywhere with just a `.env`):

```sh
make build        # CGO_ENABLED=0 go build -o bin/orca ./cmd/orca
./bin/orca
```

Other commands: `make test`, `make vet`. Flags: `-dev` (read `./web` from disk), `-env path/to/.env`.

## Layout

```
cmd/orca/            server entrypoint
internal/config/     .env loader + validation
internal/db/         SQLite (pure Go, WAL) + embedded migrations
internal/auth/       signed session cookie, login guard
internal/posts/      posts and tags: queries, validation, keyset pagination
internal/server/     routes, middleware, template rendering
web/                 templates and static assets (embedded into the binary)
```

## Security notes

- Every route except `/login` and `/static/*` requires a session; photos will be served through guarded routes only.
- The session cookie is HttpOnly, SameSite=Lax and HMAC-signed. Set `COOKIE_SECURE=true` behind HTTPS.
- Cross-site POSTs are rejected (Go's `http.CrossOriginProtection`), and a strict CSP is sent (no inline script or style).

## Milestones

1. Skeleton and auth (done)
2. Posts without photos (done)
3. Photos: upload, thumbnails, EXIF, lightbox
4. Search and tag filters
5. Import tool
6. PWA and polish
