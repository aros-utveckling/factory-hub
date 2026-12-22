-- E9: the hub sets a worker's pace slack and usage caps. NULL means empty,
-- so existing workers get the defaults. Only adds.

ALTER TABLE workers ADD COLUMN pace_ahead INTEGER;
ALTER TABLE workers ADD COLUMN cap_week INTEGER;
ALTER TABLE workers ADD COLUMN cap_5h INTEGER;
