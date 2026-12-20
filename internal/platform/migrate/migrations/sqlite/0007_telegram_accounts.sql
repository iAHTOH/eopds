CREATE TABLE telegram_accounts (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    telegram_id INTEGER UNIQUE CHECK (telegram_id > 0),
    link_hash TEXT UNIQUE,
    link_expires_ms INTEGER NOT NULL DEFAULT 0
);

UPDATE app_meta SET schema_version = 7 WHERE id = 1;
