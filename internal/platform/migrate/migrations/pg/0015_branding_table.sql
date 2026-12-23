-- Таблица брендирования для установок, чей журнал миграций разошёлся с
-- нумерацией baseline.
--
-- До схлопывания миграций в baseline 13 брендирование было миграцией 2, а
-- версия 13 в старом журнале — это 0013_read_voice.sql. Установка, чей
-- журнал помнит такую тринадцатую версию (и 14 — content_key), считает
-- набор применённым: baseline не выполняется, и таблицы branding у неё нет.
-- Тогда на каждой загрузке в журнал пишется ошибка «relation branding does
-- not exist», а «Настройки → Общие» не могут сохранить оформление.
--
-- Миграция идемпотентна: там, где branding уже создан baseline, она ничего
-- не меняет.

CREATE TABLE IF NOT EXISTS branding (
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
