-- E15: images attached to the feedback of a send back. Only adds a table, so the
-- previous hub still runs on the upgraded database. The files are in the image folder.

CREATE TABLE epic_event_images (
    event_id INTEGER NOT NULL REFERENCES epic_events(id),
    image_id INTEGER NOT NULL REFERENCES images(id),
    position INTEGER NOT NULL,
    PRIMARY KEY (event_id, image_id),
    UNIQUE (event_id, position)
);
CREATE INDEX epic_event_images_image ON epic_event_images(image_id);
