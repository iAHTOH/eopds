-- Голос серверного синтеза речи, выбранный читателем в профиле.
-- Пусто — голос из настроек сервера (Настройки -> Система -> Озвучка).
ALTER TABLE users ADD COLUMN IF NOT EXISTS read_voice text NOT NULL DEFAULT '';
UPDATE app_meta SET schema_version = 13 WHERE id = 1;
