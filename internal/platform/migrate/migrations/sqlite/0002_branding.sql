-- Миграция 2: брендирование сайта (Настройки → Общие).
--
-- Отдельная таблица вместо ключей в settings: у логотипа и основной картинки
-- есть «сырые» байты, а в settings хранятся только короткие строки.
-- Одна строка (id = 1); пустые поля означают «не задано» — тогда сайт
-- показывает встроенные значения по умолчанию из i18n/static.
--
-- logo содержит само изображение (BLOB), а logo_type/logo_etag — MIME-тип
-- и тег для кэша (ETag). Картинка главной страницы хранится файлом:
-- hero_updated_at (unix ms) — тег кэша, hero_w/hero_h — размеры для <img>.

CREATE TABLE branding (
    id              INTEGER PRIMARY KEY CHECK (id = 1),
    title           TEXT    NOT NULL DEFAULT '',  -- название сайта ('' — по умолчанию)
    tagline         TEXT    NOT NULL DEFAULT '',  -- подпись под названием
    about           TEXT    NOT NULL DEFAULT '',  -- текст главной страницы
    logo            BLOB,                         -- логотип (картинка как есть)
    logo_type       TEXT    NOT NULL DEFAULT '',  -- image/png | image/jpeg | ...
    logo_etag       TEXT    NOT NULL DEFAULT '',  -- версия логотипа для кэша
    hero_updated_at INTEGER NOT NULL DEFAULT 0,   -- unix ms загрузки картинки главной
    hero_w          INTEGER NOT NULL DEFAULT 0,   -- ширина, px
    hero_h          INTEGER NOT NULL DEFAULT 0,   -- высота, px
    updated_at      TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    updated_by_id   INTEGER REFERENCES users(id) ON DELETE SET NULL
);

INSERT OR IGNORE INTO branding (id) VALUES (1);

UPDATE app_meta SET schema_version = 2 WHERE id = 1;
