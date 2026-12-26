-- Выравнивание схемы PostgreSQL со схемой SQLite (аудит этапа 2, M-4/M-5/M-6).
--
-- Обычный btree-индекс по series.search_title нужен для ORDER BY/GROUP BY и
-- запросов с префиксом при локали, отличной от C. Индексы с text_pattern_ops
-- (books_title_prefix_idx, authors_name_prefix_idx, series_title_prefix_idx)
-- и опциональные GIN-индексы pg_trgm остаются осознанной диалектной
-- оптимизацией PostgreSQL и в SQLite не переносятся.
CREATE INDEX IF NOT EXISTS series_search_title_idx ON public.series (search_title);

-- Ссылки на bigint-идентификаторы пользователей и диалогов должны быть
-- BIGINT, а не 32-битным INTEGER: иначе на большой базе возможно переполнение.
-- Снимаем зависимые внешние ключи, меняем типы и возвращаем ограничения.
ALTER TABLE public.dm_messages DROP CONSTRAINT IF EXISTS dm_messages_conversation_id_fkey;
ALTER TABLE public.dm_notifications DROP CONSTRAINT IF EXISTS dm_notifications_conversation_id_fkey;
ALTER TABLE public.dm_participants DROP CONSTRAINT IF EXISTS dm_participants_conversation_id_fkey;

ALTER TABLE public.dm_messages
    ALTER COLUMN conversation_id TYPE BIGINT,
    ALTER COLUMN sender_id TYPE BIGINT;

ALTER TABLE public.dm_notifications
    ALTER COLUMN user_id TYPE BIGINT,
    ALTER COLUMN conversation_id TYPE BIGINT;

ALTER TABLE public.dm_participants
    ALTER COLUMN conversation_id TYPE BIGINT,
    ALTER COLUMN user_id TYPE BIGINT;

ALTER TABLE public.user_subscriptions
    ALTER COLUMN user_id TYPE BIGINT;

ALTER TABLE public.dm_messages
    ADD CONSTRAINT dm_messages_conversation_id_fkey
    FOREIGN KEY (conversation_id) REFERENCES public.dm_conversations(id) ON DELETE CASCADE;

ALTER TABLE public.dm_notifications
    ADD CONSTRAINT dm_notifications_conversation_id_fkey
    FOREIGN KEY (conversation_id) REFERENCES public.dm_conversations(id) ON DELETE CASCADE;

ALTER TABLE public.dm_participants
    ADD CONSTRAINT dm_participants_conversation_id_fkey
    FOREIGN KEY (conversation_id) REFERENCES public.dm_conversations(id) ON DELETE CASCADE;
