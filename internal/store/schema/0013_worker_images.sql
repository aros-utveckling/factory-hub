-- E14: images from workers: captions, choices between images, epic diagrams.
-- Only adds columns with defaults and tables, so the previous hub still runs
-- on the upgraded database.

ALTER TABLE message_images ADD COLUMN caption TEXT NOT NULL DEFAULT '';
ALTER TABLE message_images ADD COLUMN offered INTEGER NOT NULL DEFAULT 0;
ALTER TABLE message_images ADD COLUMN picked  INTEGER NOT NULL DEFAULT 0;

-- A worker's question offering some of its images; answered once.
CREATE TABLE image_choices (
    message_id        INTEGER PRIMARY KEY REFERENCES messages(id),
    question          TEXT NOT NULL,
    answer_message_id INTEGER REFERENCES messages(id)
);

-- Diagrams on a proposed epic.
CREATE TABLE epic_images (
    epic_id  INTEGER NOT NULL REFERENCES epics(id),
    image_id INTEGER NOT NULL REFERENCES images(id),
    position INTEGER NOT NULL,
    caption  TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (epic_id, image_id),
    UNIQUE (epic_id, position)
);
CREATE INDEX epic_images_image ON epic_images(image_id);
