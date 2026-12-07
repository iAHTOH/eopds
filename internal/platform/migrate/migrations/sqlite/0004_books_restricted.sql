-- Миграция 4: пометка книг с ограниченным доступом (DMCA).
--
-- См. подробное описание в migrations/pg/0004_books_restricted.sql:
-- книги из DEL=1 импортируются с restricted = 1, карточка видна всем,
-- скачивание - только при праве пользователя (в UI называется "Ограничено").

ALTER TABLE books ADD COLUMN restricted INTEGER DEFAULT 0 NOT NULL;

CREATE INDEX IF NOT EXISTS books_restricted_idx ON books (restricted)
    WHERE restricted <> 0;

INSERT INTO settings (key, value) VALUES ('scan.import_restricted', '1')
ON CONFLICT (key) DO NOTHING;

UPDATE app_meta SET schema_version = 4 WHERE id = 1;
