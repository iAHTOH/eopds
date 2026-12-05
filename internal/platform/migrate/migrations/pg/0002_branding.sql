-- Миграция 2: брендирование сайта (Настройки → Общие).
--
-- Отдельная таблица вместо ключей в settings: у логотипа и основной картинки
-- есть «сырые» байты, а в settings хранятся только короткие строки.
-- Одна строка (id = 1); пустые поля означают «не задано» — тогда сайт
-- показывает встроенные значения по умолчанию из i18n/static.
--
-- logo содержит само изображение (BYTEA), а logo_type/logo_etag — MIME-тип
-- и тег для кэша (ETag). Картинка главной страницы хранится файлом:
-- hero_updated_at (unix ms) — тег кэша, hero_w/hero_h — размеры для <img>.
--
-- Тексты брендирования НЕ переводятся: на каком языке ввёл администратор,
-- на том они и показываются.

CREATE TABLE branding (
    id              SMALLINT PRIMARY KEY CHECK (id = 1),
    title           TEXT    NOT NULL DEFAULT '',
    tagline         TEXT    NOT NULL DEFAULT '',
    about           TEXT    NOT NULL DEFAULT '',
    logo            BYTEA,
    logo_type       TEXT    NOT NULL DEFAULT '',
    logo_etag       TEXT    NOT NULL DEFAULT '',
    hero_updated_at BIGINT  NOT NULL DEFAULT 0,
    hero_w          INTEGER NOT NULL DEFAULT 0,
    hero_h          INTEGER NOT NULL DEFAULT 0,
    updated_at      TIMESTAMP WITH TIME ZONE DEFAULT now() NOT NULL,
    updated_by_id   BIGINT  REFERENCES users(id) ON DELETE SET NULL
);

INSERT INTO branding (id) VALUES (1) ON CONFLICT (id) DO NOTHING;

UPDATE app_meta SET schema_version = 2 WHERE id = 1;
