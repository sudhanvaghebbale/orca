-- A memory's media can be videos as well as photos. A video keeps its length (in seconds) for the
-- badge on its poster; its poster is stored like a photo's thumbnail.
ALTER TABLE photos ADD COLUMN video INTEGER NOT NULL DEFAULT 0;
ALTER TABLE photos ADD COLUMN duration INTEGER NOT NULL DEFAULT 0;
