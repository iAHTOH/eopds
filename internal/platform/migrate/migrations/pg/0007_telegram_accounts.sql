CREATE TABLE public.telegram_accounts (
    user_id bigint PRIMARY KEY REFERENCES public.users(id) ON DELETE CASCADE,
    telegram_id bigint UNIQUE CHECK (telegram_id > 0),
    link_hash text UNIQUE,
    link_expires_ms bigint NOT NULL DEFAULT 0
);

UPDATE app_meta SET schema_version = 7 WHERE id = 1;
