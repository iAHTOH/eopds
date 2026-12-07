-- Миграция 5: переводчик книги, вычитанный из самого файла.
--
-- См. подробное описание в migrations/pg/0005_books_translator.sql:
-- translator заполняется лениво при первом открытии книги, NULL - "ещё не
-- смотрели", пустая строка - "переводчика нет".

ALTER TABLE books ADD COLUMN translator TEXT;

CREATE INDEX IF NOT EXISTS books_translator_todo_idx ON books (id)
    WHERE translator IS NULL;

UPDATE app_meta SET schema_version = 5 WHERE id = 1;
