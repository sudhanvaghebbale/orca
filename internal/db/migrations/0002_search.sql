-- Full-text index over a post's caption, location and tags. Its rowid is the post id.
-- Triggers keep it in sync, so application code never has to touch it.
CREATE VIRTUAL TABLE posts_fts USING fts5(caption, location, tags, tokenize = 'unicode61 remove_diacritics 2');

-- Index posts that already exist.
INSERT INTO posts_fts (rowid, caption, location, tags)
SELECT p.id, p.caption, p.location,
       COALESCE((SELECT group_concat(t.name, ' ') FROM post_tags pt JOIN tags t ON t.id = pt.tag_id WHERE pt.post_id = p.id), '')
FROM posts p;

CREATE TRIGGER posts_fts_insert AFTER INSERT ON posts BEGIN
    INSERT INTO posts_fts (rowid, caption, location, tags) VALUES (new.id, new.caption, new.location, '');
END;

CREATE TRIGGER posts_fts_update AFTER UPDATE OF caption, location ON posts BEGIN
    UPDATE posts_fts SET caption = new.caption, location = new.location WHERE rowid = new.id;
END;

CREATE TRIGGER posts_fts_delete AFTER DELETE ON posts BEGIN
    DELETE FROM posts_fts WHERE rowid = old.id;
END;

-- Tags are replaced by deleting and re-inserting post_tags rows, so these two cover every change.
CREATE TRIGGER post_tags_fts_insert AFTER INSERT ON post_tags BEGIN
    UPDATE posts_fts SET tags = (
        SELECT COALESCE(group_concat(t.name, ' '), '') FROM post_tags pt JOIN tags t ON t.id = pt.tag_id WHERE pt.post_id = new.post_id
    ) WHERE rowid = new.post_id;
END;

CREATE TRIGGER post_tags_fts_delete AFTER DELETE ON post_tags BEGIN
    UPDATE posts_fts SET tags = (
        SELECT COALESCE(group_concat(t.name, ' '), '') FROM post_tags pt JOIN tags t ON t.id = pt.tag_id WHERE pt.post_id = old.post_id
    ) WHERE rowid = old.post_id;
END;
