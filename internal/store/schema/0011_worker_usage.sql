-- E10: the usage a worker last read. NULL means never reported. Only adds.

ALTER TABLE workers ADD COLUMN usage_week INTEGER;
ALTER TABLE workers ADD COLUMN usage_5h INTEGER;
ALTER TABLE workers ADD COLUMN usage_read_at TEXT NOT NULL DEFAULT '';
