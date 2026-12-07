-- Миграция 6: флаг "аннотация вычитана из файла".
--
-- См. подробное описание в migrations/pg/0006_books_annotation_loaded.sql:
-- NULL - "ещё не смотрели", 1 - "посмотрели" (аннотация заполнена,
-- в том числе если она пустая).

ALTER TABLE books ADD COLUMN annotation_loaded INTEGER DEFAULT NULL;

CREATE INDEX IF NOT EXISTS books_annotation_todo_idx ON books (id)
    WHERE annotation_loaded IS NULL;

UPDATE app_meta SET schema_version = 6 WHERE id = 1;
