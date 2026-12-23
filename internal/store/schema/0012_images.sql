-- E13: facts about images attached to session messages. Only adds tables, so the
-- previous hub still runs on the upgraded database. The files are in the image folder.

CREATE TABLE images (
    id            INTEGER PRIMARY KEY,
    file          TEXT NOT NULL UNIQUE,          -- name relative to the image folder
    original_name TEXT NOT NULL,
    content_type  TEXT NOT NULL,
    size          INTEGER NOT NULL,
    width         INTEGER NOT NULL,
    height        INTEGER NOT NULL,
    sha256        TEXT NOT NULL,
    created_at    TEXT NOT NULL,
    who           TEXT NOT NULL
);

CREATE TABLE message_images (
    message_id INTEGER NOT NULL REFERENCES messages(id),
    image_id   INTEGER NOT NULL REFERENCES images(id),
    position   INTEGER NOT NULL,
    PRIMARY KEY (message_id, image_id),
    UNIQUE (message_id, position)
);
CREATE INDEX message_images_image ON message_images(image_id);
