-- E16: before and after screenshots of a review. Only adds tables, so the
-- previous hub still runs on the upgraded database. The files are in the image
-- folder; their facts are in `images` (0012).

-- Every picture a run uploaded. The same bytes twice in one run are one picture.
CREATE TABLE run_images (
    run_id   INTEGER NOT NULL REFERENCES runs(id),
    image_id INTEGER NOT NULL REFERENCES images(id),
    sha256   TEXT NOT NULL,
    PRIMARY KEY (run_id, image_id),
    UNIQUE (run_id, sha256)
);

CREATE TABLE review_screenshots (
    run_id    INTEGER NOT NULL REFERENCES runs(id),
    position  INTEGER NOT NULL,
    caption   TEXT NOT NULL,
    size      TEXT NOT NULL,                       -- phone or computer
    image_id  INTEGER NOT NULL REFERENCES images(id),
    before_id INTEGER REFERENCES images(id),       -- null for a new view
    new_view  INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (run_id, position)
);
CREATE INDEX review_screenshots_image ON review_screenshots(image_id);
CREATE INDEX review_screenshots_before ON review_screenshots(before_id);

-- Why a review has no screenshots.
CREATE TABLE review_no_screenshots (
    run_id INTEGER PRIMARY KEY REFERENCES runs(id),
    reason TEXT NOT NULL
);
