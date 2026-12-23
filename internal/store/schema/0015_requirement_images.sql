-- E17: reference pictures on requirement versions. Only adds a table, so the
-- previous hub still runs on the upgraded database. The files are in the image folder.

CREATE TABLE requirement_images (
    version_id INTEGER NOT NULL REFERENCES requirement_versions(id),
    image_id   INTEGER NOT NULL REFERENCES images(id),
    position   INTEGER NOT NULL,
    caption    TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (version_id, image_id),
    UNIQUE (version_id, position)
);
CREATE INDEX requirement_images_image ON requirement_images(image_id);
