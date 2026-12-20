ALTER TABLE users ADD COLUMN opds_format TEXT NOT NULL DEFAULT ''
    CHECK (opds_format IN ('', 'fb2', 'fb2+zip', 'epub', 'epub2', 'kepub'));

UPDATE app_meta SET schema_version = 11 WHERE id = 1;
