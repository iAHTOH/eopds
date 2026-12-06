-- Миграция 3: системный ключ настроек для «оценки библиотеки».
--
-- Рейтинг книги из INPX (LIBRATE) хранится строкой в book_ratings от
-- служебного пользователя. Схему для этого менять не нужно.
--
-- ВАЖНО: служебного пользователя здесь НЕ создаём — в users всего одна
-- «глобальная» запись libuser получает id 1 и ломает любые сиды/переносы
-- с уже занятыми id (в т.ч. root-админа). Идентификатор служебного
-- пользователя создаётся лениво в коде (store.EnsureLibraryUser) и
-- сохраняется в settings. Таблица settings уже существует с baseline.

INSERT INTO settings (key, value) VALUES ('library.user_id', '')
ON CONFLICT (key) DO NOTHING;

UPDATE app_meta SET schema_version = 3 WHERE id = 1;
