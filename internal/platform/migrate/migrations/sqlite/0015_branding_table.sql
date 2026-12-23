-- Таблица брендирования для установок, чей журнал миграций разошёлся с
-- нумерацией baseline (см. пояснение в pg/0015_branding_table.sql).
-- Миграция идемпотентна: там, где branding уже создан baseline, она ничего
-- не меняет.

CREATE TABLE IF NOT EXISTS branding (
    id              INTEGER PRIMARY KEY CHECK (id = 1),
    title           TEXT    NOT NULL DEFAULT '',
    tagline         TEXT    NOT NULL DEFAULT '',
    about           TEXT    NOT NULL DEFAULT '',
    logo            BLOB,
    logo_type       TEXT    NOT NULL DEFAULT '',
    logo_etag       TEXT    NOT NULL DEFAULT '',
    hero_updated_at INTEGER NOT NULL DEFAULT 0,
    hero_w          INTEGER NOT NULL DEFAULT 0,
    hero_h          INTEGER NOT NULL DEFAULT 0,
    updated_at      TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    updated_by_id   INTEGER REFERENCES users(id) ON DELETE SET NULL
);

INSERT OR IGNORE INTO branding (id) VALUES (1);
