-- Выравнивание схемы SQLite со схемой PostgreSQL (аудит этапа 2, M-4/M-5/M-6).
--
-- В SQLite колонка mail_sent.created_at отсутствовала, хотя в PostgreSQL она
-- есть. Пересобираем таблицу, чтобы новая колонка получила непустой DEFAULT
-- в том же ISO-8601 формате, что и остальные таблицы SQLite (ALTER TABLE
-- ADD COLUMN не допускает выражение в DEFAULT).
--
-- Индекс series_search_title_idx в SQLite уже создан baseline. PG-специфичные
-- индексы *_prefix_idx и GIN pg_trgm в SQLite намеренно не создаются: это
-- диалектная оптимизация PostgreSQL.

CREATE TABLE mail_sent_new (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    ts         INTEGER NOT NULL,
    recipient  TEXT    NOT NULL,
    subject    TEXT    NOT NULL DEFAULT '',
    template   TEXT    NOT NULL DEFAULT '',
    status     TEXT    NOT NULL DEFAULT 'queued'
               CHECK (status IN ('queued', 'sent', 'error')),
    error      TEXT    NOT NULL DEFAULT '',
    message_id TEXT    NOT NULL DEFAULT '',
    lang       TEXT    NOT NULL DEFAULT '',
    user_id    INTEGER REFERENCES users(id) ON DELETE SET NULL,
    created_at TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
);

INSERT INTO mail_sent_new
    (id, ts, recipient, subject, template, status, error, message_id, lang, user_id, created_at)
SELECT
    id, ts, recipient, subject, template, status, error, message_id, lang, user_id,
    strftime('%Y-%m-%dT%H:%M:%SZ', ts / 1000, 'unixepoch')
FROM mail_sent;

DROP TABLE mail_sent;
ALTER TABLE mail_sent_new RENAME TO mail_sent;

CREATE INDEX mail_sent_ts_idx        ON mail_sent (ts DESC);
CREATE INDEX mail_sent_recipient_idx ON mail_sent (recipient);
