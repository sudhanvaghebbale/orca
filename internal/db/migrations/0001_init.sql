-- `date` is a naive local time ("2026-11-17T14:03"), the same shape as EXIF and <input type=datetime-local>,
-- so grouping posts by month is a string prefix with no timezone drift.
CREATE TABLE posts (
    id         INTEGER PRIMARY KEY,
    caption    TEXT NOT NULL DEFAULT '',
    location   TEXT NOT NULL DEFAULT '',
    date       TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
CREATE INDEX posts_by_date ON posts (date DESC, id DESC);

CREATE TABLE photos (
    id           INTEGER PRIMARY KEY,
    post_id      INTEGER NOT NULL REFERENCES posts (id) ON DELETE CASCADE,
    position     INTEGER NOT NULL,
    file         TEXT NOT NULL,
    width        INTEGER NOT NULL,
    height       INTEGER NOT NULL,
    taken_at     TEXT,
    lat          REAL,
    lon          REAL,
    has_original INTEGER NOT NULL DEFAULT 0,
    source_hash  TEXT UNIQUE
);
CREATE INDEX photos_by_post ON photos (post_id, position);

CREATE TABLE tags (
    id   INTEGER PRIMARY KEY,
    name TEXT NOT NULL UNIQUE
);

CREATE TABLE post_tags (
    post_id INTEGER NOT NULL REFERENCES posts (id) ON DELETE CASCADE,
    tag_id  INTEGER NOT NULL REFERENCES tags (id) ON DELETE CASCADE,
    PRIMARY KEY (post_id, tag_id)
);
CREATE INDEX post_tags_by_tag ON post_tags (tag_id, post_id);
