-- A memory can be marked as a favourite. The partial index keeps the favourites list quick however
-- large the library grows, and costs nothing for memories that aren't favourites.
ALTER TABLE posts ADD COLUMN favorite INTEGER NOT NULL DEFAULT 0;
CREATE INDEX posts_favorites ON posts (date DESC, id DESC) WHERE favorite = 1;
