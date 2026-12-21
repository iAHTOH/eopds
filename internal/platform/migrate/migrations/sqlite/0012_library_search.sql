CREATE INDEX IF NOT EXISTS series_search_title_idx ON series (search_title);
UPDATE app_meta SET schema_version = 12 WHERE id = 1;
