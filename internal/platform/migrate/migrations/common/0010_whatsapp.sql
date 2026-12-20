CREATE TABLE whatsapp_accounts (
    user_id BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    bot_number TEXT NOT NULL,
    chat_id TEXT,
    link_hash TEXT UNIQUE,
    link_expires_ms BIGINT NOT NULL DEFAULT 0
);

CREATE TABLE whatsapp_addresses (
    bot_number TEXT NOT NULL,
    address TEXT NOT NULL,
    user_id BIGINT NOT NULL REFERENCES whatsapp_accounts(user_id) ON DELETE CASCADE,
    PRIMARY KEY (bot_number, address)
);
CREATE INDEX whatsapp_addresses_user_idx ON whatsapp_addresses(user_id);

UPDATE app_meta SET schema_version = 10 WHERE id = 1;
