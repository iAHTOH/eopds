-- Миграция 13: полная схема ядра (SQLite).
--
-- Этот файл — ЕДИНЫЙ baseline: итоговая схема (schema_version = 13),
-- схлопнутая из 13 последовательных миграций. Решение «схлопнуть» схему в
-- один файл принято осознанно, пока стенд тестовый: новую установку можно
-- прочитать целиком в одном месте. Движок миграций (internal/migrate)
-- по-прежнему поддерживает набор NNNN_*.sql — будущие изменения оформляются
-- файлами 0014_*.sql и т.д. с инкрементом app_meta.schema_version.
--
-- Установка, остановившаяся на промежуточной версии (меньше 13), после
-- схлопывания не обновляется: движок сообщает об этом ошибкой, а не падает
-- на CREATE TABLE. Такую установку нужно обновить пошагово до 0.1.72.
--
-- Типы SQLite динамические: INTEGER (rowid-идентификаторы), TEXT (время в
-- RFC3339 UTC), INTEGER для флагов/размеров. Соответствие PG-схеме — по смыслу.
--

PRAGMA foreign_keys = ON;

CREATE TABLE app_meta (
    id             INTEGER PRIMARY KEY CHECK (id = 1),
    schema_version INTEGER NOT NULL,
    app_version    TEXT    NOT NULL DEFAULT '',
    installed_at   TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    last_scan_at   TEXT
);
INSERT INTO app_meta (id, schema_version) VALUES (1, 13);

CREATE TABLE schema_migrations (
    version     INTEGER PRIMARY KEY,
    applied_at  TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    description TEXT    NOT NULL DEFAULT ''
);
INSERT INTO schema_migrations (version, description) VALUES (13, 'полная схема (baseline, схлопнуто из 13 миграций)');

CREATE TABLE counters (
    name       TEXT    PRIMARY KEY,
    value      INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
);

CREATE TABLE scan_runs (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    started_at    TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    finished_at   TEXT,
    status        TEXT    NOT NULL DEFAULT 'running',
    books_added   INTEGER NOT NULL DEFAULT 0,
    books_removed INTEGER NOT NULL DEFAULT 0,
    books_skipped INTEGER NOT NULL DEFAULT 0,
    error         TEXT
);

CREATE TABLE catalogs (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    parent_id  INTEGER REFERENCES catalogs(id) ON DELETE CASCADE,
    name       TEXT    NOT NULL,
    path       TEXT    NOT NULL,
    kind       INTEGER NOT NULL DEFAULT 0,
    size_bytes INTEGER NOT NULL DEFAULT 0,
    mtime      TEXT
);
CREATE INDEX catalogs_parent_name_idx ON catalogs (parent_id, name);
CREATE UNIQUE INDEX catalogs_path_uidx ON catalogs (path);

CREATE TABLE books (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    catalog_id     INTEGER NOT NULL REFERENCES catalogs(id) ON DELETE CASCADE,
    filename       TEXT    NOT NULL,
    path           TEXT    NOT NULL,
    format         TEXT    NOT NULL DEFAULT '',
    size_bytes     INTEGER NOT NULL DEFAULT 0,
    title          TEXT    NOT NULL DEFAULT '',
    search_title   TEXT    NOT NULL DEFAULT '',
    original_title TEXT,
    annotation     TEXT    NOT NULL DEFAULT '',
    isbn           TEXT,
    publisher      TEXT,
    publish_year   INTEGER,
    docdate        TEXT    NOT NULL DEFAULT '',
    lang           TEXT    NOT NULL DEFAULT '',
    lang_code      INTEGER NOT NULL DEFAULT 9,
    kind           INTEGER NOT NULL DEFAULT 0,
    avail          INTEGER NOT NULL DEFAULT 2,
    source         TEXT,
    external_id    TEXT,
    added_at       TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    updated_at     TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
);
CREATE UNIQUE INDEX books_path_filename_uidx ON books (path, filename);
CREATE INDEX books_search_title_idx ON books (search_title);
CREATE INDEX books_lang_title_idx   ON books (lang_code, search_title);
CREATE INDEX books_avail_idx        ON books (avail);
CREATE INDEX books_catalog_idx      ON books (catalog_id);

CREATE TABLE authors (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    full_name        TEXT    NOT NULL,
    search_full_name TEXT    NOT NULL DEFAULT '',
    lang_code        INTEGER NOT NULL DEFAULT 9
);
CREATE UNIQUE INDEX authors_full_name_uidx ON authors (full_name);
CREATE INDEX authors_search_name_idx ON authors (search_full_name);

CREATE TABLE book_authors (
    book_id   INTEGER NOT NULL REFERENCES books(id)   ON DELETE CASCADE,
    author_id INTEGER NOT NULL REFERENCES authors(id) ON DELETE CASCADE,
    PRIMARY KEY (book_id, author_id)
);
CREATE INDEX book_authors_author_idx ON book_authors (author_id, book_id);

CREATE TABLE genres (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    code       TEXT NOT NULL,
    section    TEXT NOT NULL DEFAULT '',
    subsection TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX genres_code_uidx ON genres (code);

CREATE TABLE book_genres (
    book_id  INTEGER NOT NULL REFERENCES books(id)  ON DELETE CASCADE,
    genre_id INTEGER NOT NULL REFERENCES genres(id) ON DELETE CASCADE,
    PRIMARY KEY (book_id, genre_id)
);
CREATE INDEX book_genres_genre_idx ON book_genres (genre_id, book_id);

CREATE TABLE series (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    title        TEXT    NOT NULL,
    search_title TEXT    NOT NULL DEFAULT '',
    lang_code    INTEGER NOT NULL DEFAULT 9
);
CREATE UNIQUE INDEX series_title_uidx ON series (title);

CREATE TABLE book_series (
    book_id   INTEGER NOT NULL REFERENCES books(id)  ON DELETE CASCADE,
    series_id INTEGER NOT NULL REFERENCES series(id) ON DELETE CASCADE,
    seq_no    INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (book_id, series_id)
);
CREATE INDEX book_series_series_idx ON book_series (series_id, seq_no);

CREATE TABLE users (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    username      TEXT    NOT NULL,
    email         TEXT,
    password_hash TEXT    NOT NULL DEFAULT '',
    role          TEXT    NOT NULL DEFAULT 'reader'
                  CHECK (role IN ('admin', 'moderator', 'reader')),
    is_root       INTEGER NOT NULL DEFAULT 0,
    is_active     INTEGER NOT NULL DEFAULT 1,
    notify_new_books    INTEGER NOT NULL DEFAULT 0,
    notify_new_versions INTEGER NOT NULL DEFAULT 0,
    messenger_kind TEXT,
    messenger_id   TEXT,
    -- Профиль (миграция 5) и подтверждение почты (миграция 9).
    display_name      TEXT    NOT NULL DEFAULT '',
    avatar            TEXT,
    allow_adult       INTEGER NOT NULL DEFAULT 1,
    pref_lang         TEXT    NOT NULL DEFAULT '',
    pref_theme        TEXT    NOT NULL DEFAULT '',
    read_font         TEXT    NOT NULL DEFAULT '',
    read_font_size    INTEGER NOT NULL DEFAULT 0,
    email_verified_at INTEGER,
    must_change_password INTEGER NOT NULL DEFAULT 0,
    created_at    TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
);
CREATE UNIQUE INDEX users_username_uidx ON users (username);
-- Ровно один root-админ.
CREATE UNIQUE INDEX users_root_uidx ON users (is_root) WHERE is_root = 1;

CREATE TABLE invites (
    id            TEXT PRIMARY KEY,
    email         TEXT NOT NULL,
    role          TEXT NOT NULL DEFAULT 'reader'
                  CHECK (role IN ('admin', 'moderator', 'reader')),
    token         TEXT NOT NULL,
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    expires_at    TEXT,
    accepted_at   TEXT,
    created_by_id INTEGER REFERENCES users(id) ON DELETE SET NULL
);
CREATE UNIQUE INDEX invites_token_uidx ON invites (token);

CREATE TABLE registration_requests (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    email         TEXT    NOT NULL,
    message       TEXT,
    status        TEXT    NOT NULL DEFAULT 'new'
                  CHECK (status IN ('new', 'approved', 'rejected')),
    created_at    TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    handled_at    TEXT,
    handled_by_id INTEGER REFERENCES users(id) ON DELETE SET NULL
);
CREATE INDEX registration_requests_status_idx ON registration_requests (status, created_at);

CREATE TABLE audit_log (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    actor_id    INTEGER REFERENCES users(id) ON DELETE SET NULL,
    actor_name  TEXT    NOT NULL DEFAULT '',
    action      TEXT    NOT NULL,
    target_type TEXT    NOT NULL,
    target_id   TEXT,
    details     TEXT,
    created_at  TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
);
CREATE INDEX audit_log_created_idx ON audit_log (created_at);
CREATE INDEX audit_log_target_idx  ON audit_log (target_type, target_id);

CREATE TABLE settings (
    key           TEXT    PRIMARY KEY,
    value         TEXT    NOT NULL DEFAULT '',
    updated_at    TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    updated_by_id INTEGER REFERENCES users(id) ON DELETE SET NULL
);

CREATE TABLE sessions (
    id         TEXT    PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    expires_at TEXT    NOT NULL,
    data       TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX sessions_user_idx ON sessions (user_id);

CREATE TABLE bookshelf (
    user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    book_id      INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    added_at     TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    last_read_at TEXT,
    PRIMARY KEY (user_id, book_id)
);
CREATE INDEX bookshelf_user_read_idx ON bookshelf (user_id, last_read_at);

CREATE TABLE bookmarks (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    book_id    INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    position   TEXT    NOT NULL DEFAULT '',
    note       TEXT,
    created_at TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
);
CREATE INDEX bookmarks_user_book_idx ON bookmarks (user_id, book_id);

CREATE TABLE annotations_cache (
    book_id    INTEGER PRIMARY KEY REFERENCES books(id) ON DELETE CASCADE,
    source     TEXT NOT NULL DEFAULT '',
    text       TEXT NOT NULL DEFAULT '',
    fetched_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
);

CREATE TABLE book_covers (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    book_id    INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    kind       INTEGER NOT NULL DEFAULT 1,
    source     TEXT    NOT NULL DEFAULT 'extracted',
    format     TEXT    NOT NULL DEFAULT 'jpeg',
    width      INTEGER NOT NULL DEFAULT 0,
    height     INTEGER NOT NULL DEFAULT 0,
    size_bytes INTEGER NOT NULL DEFAULT 0,
    file_path  TEXT    NOT NULL DEFAULT '',
    fetched_at TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
);
CREATE UNIQUE INDEX book_covers_book_kind_uidx ON book_covers (book_id, kind);

CREATE TABLE downloads (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    book_id       INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    user_id       INTEGER REFERENCES users(id) ON DELETE SET NULL,
    downloaded_at TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    format        TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX downloads_downloaded_at_idx ON downloads (downloaded_at);
CREATE INDEX downloads_book_idx ON downloads (book_id);
-- Одна запись на (пользователь, книга) для залогиненных (миграция 7).
CREATE UNIQUE INDEX downloads_book_user_uidx
    ON downloads (book_id, user_id) WHERE user_id IS NOT NULL;
-- =====================================================================
-- Объекты из бывших миграций 3, 4, 6, 8, 11 (встроены в baseline).
-- =====================================================================

-- Миграция 3: отпечатки прочитанных файлов (инкрементальный скан).
CREATE TABLE scan_files (
    path  TEXT   PRIMARY KEY,
    size  BIGINT NOT NULL DEFAULT 0,
    mtime BIGINT NOT NULL DEFAULT 0   -- unix-время в наносекундах (int64)
);

-- Миграция 4: сообщения системы (журнал событий дашборда).
CREATE TABLE system_events (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    ts         INTEGER     NOT NULL,                 -- unix ms
    level      TEXT        NOT NULL DEFAULT 'info',  -- info | warn | error
    category   TEXT        NOT NULL,                 -- scan.error, book.download, ...
    actor      TEXT        NOT NULL DEFAULT '',      -- имя пользователя ('' — система)
    actor_role TEXT        NOT NULL DEFAULT '',      -- admin | moderator | reader | ''
    args       TEXT        NOT NULL DEFAULT '{}',    -- JSON с подстановками
    created_at TEXT        NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
);
CREATE INDEX system_events_ts_idx ON system_events (ts);

-- Миграция 6: оценки и отзывы к книгам.
CREATE TABLE book_ratings (
    book_id    INTEGER  NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    user_id    INTEGER  NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    score      INTEGER  NOT NULL CHECK (score >= 0 AND score <= 10),
    created_at TEXT     NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    updated_at TEXT     NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    PRIMARY KEY (book_id, user_id)
);
CREATE INDEX book_ratings_user_idx ON book_ratings (user_id);

CREATE TABLE book_comments (
    id         INTEGER  PRIMARY KEY AUTOINCREMENT,
    book_id    INTEGER  NOT NULL REFERENCES books(id)  ON DELETE CASCADE,
    user_id    INTEGER  NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    body       TEXT     NOT NULL,
    created_at TEXT     NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    updated_at TEXT     NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
);
CREATE INDEX book_comments_book_idx ON book_comments (book_id, created_at DESC);
CREATE INDEX book_comments_user_idx ON book_comments (user_id);

-- Миграция 8: исходящая почта (SMTP), журнал отправок, токены подтверждения.
CREATE TABLE mail_smtp (
    id             INTEGER  PRIMARY KEY CHECK (id = 1),
    enabled        INTEGER  NOT NULL DEFAULT 0,
    host           TEXT     NOT NULL DEFAULT '',
    port           INTEGER  NOT NULL DEFAULT 587,
    security       TEXT     NOT NULL DEFAULT 'starttls'
                   CHECK (security IN ('smtps', 'starttls', 'none')),
    username       TEXT     NOT NULL DEFAULT '',
    password       TEXT     NOT NULL DEFAULT '',
    from_addr      TEXT     NOT NULL DEFAULT '',
    from_name      TEXT     NOT NULL DEFAULT '',
    reply_to       TEXT     NOT NULL DEFAULT '',
    verified_at    INTEGER  NOT NULL DEFAULT 0,
    verify_message TEXT     NOT NULL DEFAULT '',
    updated_at     TEXT     NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    updated_by_id  INTEGER  REFERENCES users(id) ON DELETE SET NULL
);

CREATE TABLE mail_sent (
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
    user_id    INTEGER REFERENCES users(id) ON DELETE SET NULL
);
CREATE INDEX mail_sent_ts_idx        ON mail_sent (ts DESC);
CREATE INDEX mail_sent_recipient_idx ON mail_sent (recipient);

-- email_tokens уже с полным CHECK (включая verify_email_code из миграции 10).
CREATE TABLE email_tokens (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    email      TEXT    NOT NULL,
    kind       TEXT    NOT NULL
               CHECK (kind IN ('reset_password', 'verify_email',
                      'verify_email_code')),
    token_hash TEXT    NOT NULL,
    ts         INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    used_at    INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX email_tokens_hash_uidx ON email_tokens (token_hash);
CREATE INDEX email_tokens_user_idx ON email_tokens (user_id, kind);

-- Миграция 11: личные сообщения (ЛС) и подписки.
CREATE TABLE dm_conversations (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    kind            TEXT NOT NULL DEFAULT 'direct'
                    CHECK (kind IN ('direct', 'group')),
    created_at      TEXT NOT NULL DEFAULT (CURRENT_TIMESTAMP),
    last_message_at TEXT
);
CREATE INDEX dm_conversations_last_idx ON dm_conversations (last_message_at DESC);

CREATE TABLE dm_participants (
    conversation_id INTEGER NOT NULL REFERENCES dm_conversations(id) ON DELETE CASCADE,
    user_id         INTEGER NOT NULL,
    joined_at       TEXT NOT NULL DEFAULT (CURRENT_TIMESTAMP),
    last_read_at    TEXT,
    hidden_at       TEXT,
    mute_email      INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (conversation_id, user_id)
);
CREATE INDEX dm_participants_user_idx ON dm_participants (user_id);

CREATE TABLE dm_messages (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    conversation_id INTEGER NOT NULL REFERENCES dm_conversations(id) ON DELETE CASCADE,
    sender_id       INTEGER NOT NULL,
    body            TEXT NOT NULL,
    created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%d %H:%M:%f','now')),
    edited_at       TEXT,
    deleted_at      TEXT
);
CREATE INDEX dm_messages_conv_idx ON dm_messages (conversation_id, id);

CREATE TABLE dm_notifications (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id         INTEGER NOT NULL,
    conversation_id INTEGER NOT NULL REFERENCES dm_conversations(id) ON DELETE CASCADE,
    created_at      TEXT NOT NULL DEFAULT (CURRENT_TIMESTAMP),
    due_at          TEXT NOT NULL,
    sent_at         TEXT,
    error           TEXT
);
CREATE UNIQUE INDEX dm_notifications_pending_uidx
    ON dm_notifications (user_id, conversation_id) WHERE sent_at IS NULL;
CREATE INDEX dm_notifications_due_idx ON dm_notifications (due_at) WHERE sent_at IS NULL;

CREATE TABLE user_subscriptions (
    user_id    INTEGER NOT NULL,
    kind       TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT (CURRENT_TIMESTAMP),
    PRIMARY KEY (user_id, kind)
);

-- Настройки отправки писем о новых поступлениях (в таблице settings).
INSERT OR IGNORE INTO settings (key, value)
    VALUES ('subscriptions.new_books_interval_hours', '24'),
           ('subscriptions.new_books_period_days', '1');

-- Фиксация базовой миграции и итоговой версии схемы.
UPDATE app_meta SET schema_version = 13 WHERE id = 1;

-- Из миграции 2: 0002_branding.sql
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

-- Из миграции 3: 0003_library_user.sql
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

-- Из миграции 4: 0004_books_restricted.sql
-- Миграция 4: пометка книг с ограниченным доступом (DMCA).
--
-- См. подробное описание в migrations/pg/0004_books_restricted.sql:
-- книги из DEL=1 импортируются с restricted = 1, карточка видна всем,
-- скачивание - только при праве пользователя (в UI называется "Ограничено").

ALTER TABLE books ADD COLUMN restricted INTEGER DEFAULT 0 NOT NULL;

CREATE INDEX IF NOT EXISTS books_restricted_idx ON books (restricted)
    WHERE restricted <> 0;

INSERT INTO settings (key, value) VALUES ('scan.import_restricted', '1')
ON CONFLICT (key) DO NOTHING;

-- Из миграции 5: 0005_books_translator.sql
-- Миграция 5: переводчик книги, вычитанный из самого файла.
--
-- См. подробное описание в migrations/pg/0005_books_translator.sql:
-- translator заполняется лениво при первом открытии книги, NULL - "ещё не
-- смотрели", пустая строка - "переводчика нет".

ALTER TABLE books ADD COLUMN translator TEXT;

CREATE INDEX IF NOT EXISTS books_translator_todo_idx ON books (id)
    WHERE translator IS NULL;

-- Из миграции 6: 0006_books_annotation_loaded.sql
-- Миграция 6: флаг "аннотация вычитана из файла".
--
-- См. подробное описание в migrations/pg/0006_books_annotation_loaded.sql:
-- NULL - "ещё не смотрели", 1 - "посмотрели" (аннотация заполнена,
-- в том числе если она пустая).

ALTER TABLE books ADD COLUMN annotation_loaded INTEGER DEFAULT NULL;

CREATE INDEX IF NOT EXISTS books_annotation_todo_idx ON books (id)
    WHERE annotation_loaded IS NULL;

-- Из миграции 7: 0007_telegram_accounts.sql
CREATE TABLE telegram_accounts (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    telegram_id INTEGER UNIQUE CHECK (telegram_id > 0),
    link_hash TEXT UNIQUE,
    link_expires_ms INTEGER NOT NULL DEFAULT 0
);

-- Из миграции 8: 0008_genre_catalogue.sql
-- FB2 genre codes, labels and legacy aliases adapted from Fb2Fix's genrestransfer.xml.
-- Source: https://github.com/Gremlin2/Fb2Fix/blob/17f5425a9b94ec13414efe9ea2e57ff27f16476f/genrestransfer.xml
-- Apache-2.0. See docs/third-party/fb2fix.LICENSE and NOTICE.
-- A code listed in several upstream sections has one primary section here.

CREATE TABLE genre_groups (
    code TEXT PRIMARY KEY,
    title_ru TEXT NOT NULL,
    title_en TEXT NOT NULL
);
ALTER TABLE genres ADD COLUMN title_en TEXT NOT NULL DEFAULT '';
ALTER TABLE books ADD COLUMN genres_manual SMALLINT NOT NULL DEFAULT 0;
CREATE TABLE genre_aliases (
    code TEXT PRIMARY KEY,
    genre_id BIGINT NOT NULL REFERENCES genres(id) ON DELETE CASCADE
);
CREATE TABLE legacy_book_genres (
    code TEXT NOT NULL,
    book_id BIGINT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    PRIMARY KEY (code, book_id)
);
CREATE INDEX legacy_book_genres_book_idx ON legacy_book_genres(book_id);

INSERT INTO genre_groups (code, title_ru, title_en) VALUES
    ('sf', 'Фантастика, Фэнтэзи', 'SF, Fantasy'),
    ('detective', 'Детективы, Боевики', 'Detectives, Thrillers'),
    ('prose', 'Проза', 'Prose'),
    ('love', 'Любовные романы', 'Romance'),
    ('adventure', 'Приключения', 'Adventure'),
    ('children', 'Детское', 'Children''s'),
    ('poetry', 'Поэзия, Драматургия', 'Poetry, Dramaturgy'),
    ('antique', 'Старинное', 'Antique'),
    ('science', 'Наука, Образование', 'Science, Education'),
    ('computers', 'Компьютеры', 'Computers'),
    ('reference', 'Справочники', 'Reference'),
    ('nonfiction', 'Документальное', 'Nonfiction'),
    ('religion', 'Религия', 'Religion'),
    ('humor', 'Юмор', 'Humor'),
    ('home', 'Дом, Семья', 'Home, Family'),
    ('unknown', 'Неизвестный', 'Unknown');

INSERT INTO genres (code, section, subsection, title_en) VALUES
    ('adv_animal', 'adventure', 'Природа и Животные', 'Nature & Animals'),
    ('adv_geo', 'adventure', 'Путешествия и География', 'Travel & Geography'),
    ('adv_history', 'adventure', 'Исторические Приключения', 'History'),
    ('adv_indian', 'adventure', 'Приключения: Индейцы', 'Indians'),
    ('adv_maritime', 'adventure', 'Морские Приключения', 'Maritime Fiction'),
    ('adv_western', 'adventure', 'Вестерны', 'Western'),
    ('adventure', 'adventure', 'Приключения: Прочее', 'Misk Adventures'),
    ('antique', 'antique', 'Старинная Литература: Прочее', 'Other Antique'),
    ('antique_ant', 'antique', 'Античная Литература', 'Antique Literature'),
    ('antique_east', 'antique', 'Древневосточная Литература', 'Antique East Literature'),
    ('antique_european', 'antique', 'Европейская Старинная Литература', 'European Literature'),
    ('antique_myths', 'antique', 'Мифы. Легенды. Эпос', 'Myths. Legends. Epos'),
    ('antique_russian', 'antique', 'Древнерусская Литература', 'Antique Russian Literature'),
    ('child_adv', 'children', 'Детские Приключения', 'Adventures for Kids'),
    ('child_det', 'children', 'Детские Остросюжетные', 'Detectives & Thrillers'),
    ('child_education', 'children', 'Детская Образовательная литература', 'Education for Kids'),
    ('child_prose', 'children', 'Детская Проза', 'Prose for Kids'),
    ('child_sf', 'children', 'Детская Фантастика', 'Science Fiction for Kids'),
    ('child_tale', 'children', 'Сказки', 'Fairy Tales'),
    ('child_verse', 'children', 'Детские Стихи', 'Verses'),
    ('children', 'children', 'Детское: Прочее', 'For Kids: Misk'),
    ('cinema_theatre', 'nonfiction', 'Кино и театр', 'Cinema and theatre'),
    ('city_fantasy', 'sf', 'Городское фэнтези', 'Urban fantasy'),
    ('comp_db', 'computers', 'Базы Данных', 'Databases'),
    ('comp_hard', 'computers', 'Компьютерное Железо', 'Hardware'),
    ('comp_osnet', 'computers', 'ОС и Сети', 'OS & Networking'),
    ('comp_programming', 'computers', 'Программирование', 'Programming'),
    ('comp_soft', 'computers', 'Программы', 'Software'),
    ('comp_www', 'computers', 'Интернет', 'Internet'),
    ('computers', 'computers', 'Компьютеры: Прочее', 'Computers: Misk'),
    ('design', 'nonfiction', 'Искусство, Дизайн', 'Art, Design'),
    ('det_action', 'detective', 'Боевики', 'Action'),
    ('det_classic', 'detective', 'Классический Детектив', 'Classical Detective'),
    ('det_crime', 'detective', 'Криминальный Детектив', 'Crime Detective'),
    ('det_espionage', 'detective', 'Шпионский Детектив', 'Espionage Detective'),
    ('det_hard', 'detective', 'Крутой Детектив', 'Hard-boiled Detective'),
    ('det_history', 'detective', 'Исторический Детектив', 'Historical Detective'),
    ('det_irony', 'detective', 'Иронический Детектив', 'Ironical Detective'),
    ('det_maniac', 'detective', 'Маньяки', 'Maniacs'),
    ('det_police', 'detective', 'Полицейский Детектив', 'Police Stories'),
    ('det_political', 'detective', 'Политический Детектив', 'Political Detective'),
    ('detective', 'detective', 'Детектив', 'Detective'),
    ('dramaturgy', 'poetry', 'Драматургия', 'Dramaturgy'),
    ('economics', 'science', 'Экономика', 'Economics'),
    ('essays', 'nonfiction', 'Эссе', 'Essays'),
    ('foreign_language', 'science', 'Иностранные языки', 'Foreign languages'),
    ('geography_book', 'science', 'География', 'Geography'),
    ('historical_fantasy', 'sf', 'Историческое фэнтези', 'Historical fantasy'),
    ('home', 'home', 'Дом и Семья: Прочее', 'Home: Other'),
    ('home_cooking', 'home', 'Кулинария', 'Cooking'),
    ('home_crafts', 'home', 'Хобби, Ремесла', 'Hobbies & Crafts'),
    ('home_diy', 'home', 'Сделай Сам', 'Do it yourself'),
    ('home_entertain', 'home', 'Развлечения', 'Entertaining'),
    ('home_garden', 'home', 'Сад и Огород', 'Garden'),
    ('home_health', 'home', 'Здоровье', 'Health'),
    ('home_pets', 'home', 'Домашние Животные', 'Pets'),
    ('home_sex', 'home', 'Эротика, Секс', 'Erotica, Sex'),
    ('home_sport', 'home', 'Спорт', 'Sports'),
    ('humor', 'humor', 'Юмор: Прочее', 'Misk Humor'),
    ('humor_anecdote', 'humor', 'Анекдоты', 'Anecdote'),
    ('humor_fantasy', 'humor', 'Юмористическое фэнтези', 'Humorous fantasy'),
    ('humor_prose', 'humor', 'Юмористическая Проза', 'Humor Prose'),
    ('humor_verse', 'humor', 'Юмористические Стихи', 'Humor Verses'),
    ('love_contemporary', 'love', 'Современные Любовные Романы', 'Contemporary Romance'),
    ('love_detective', 'love', 'Остросюжетные Любовные Романы', 'Detective Romance'),
    ('love_erotica', 'love', 'Эротика', 'Erotica'),
    ('love_fantasy', 'love', 'Любовное фэнтези', 'Romantic fantasy'),
    ('love_history', 'love', 'Исторические Любовные Романы', 'Historical Romance'),
    ('love_sf', 'love', 'Фантастический любовный роман', 'Science-fiction romance'),
    ('love_short', 'love', 'Короткие Любовные Романы', 'Short Romance'),
    ('nonf_biography', 'nonfiction', 'Биографии и Мемуары', 'Biography & Memoirs'),
    ('nonf_criticism', 'nonfiction', 'Критика', 'Criticism'),
    ('nonf_publicism', 'nonfiction', 'Публицистика', 'Publicism'),
    ('nonfiction', 'nonfiction', 'Документальное: Прочее', 'Misk Nonfiction'),
    ('pedagogy_book', 'science', 'Педагогика', 'Pedagogy'),
    ('poetry', 'poetry', 'Поэзия', 'Poetry'),
    ('popadanec', 'sf', 'Попаданцы', 'Portal fiction'),
    ('prose', 'prose', 'Проза', 'Prose'),
    ('prose_classic', 'prose', 'Классическая Проза', 'Classics Prose'),
    ('prose_contemporary', 'prose', 'Современная Проза', 'Contemporary Prose'),
    ('prose_counter', 'prose', 'Контркультура', 'Counterculture'),
    ('prose_history', 'prose', 'Историческая Проза', 'Historical Prose'),
    ('prose_military', 'prose', 'Военная проза', 'Military fiction'),
    ('prose_rus_classic', 'prose', 'Русская Классика', 'Russian Classics'),
    ('prose_su_classics', 'prose', 'Советская Классика', 'Soviet Classics'),
    ('ref_dict', 'reference', 'Словари', 'Dictionaries'),
    ('ref_encyc', 'reference', 'Энциклопедии', 'Encyclopedias'),
    ('ref_guide', 'reference', 'Руководства', 'Guidebooks'),
    ('ref_ref', 'reference', 'Справочники', 'Reference'),
    ('reference', 'reference', 'Справочная Литература: Прочее', 'Misk References'),
    ('religion', 'religion', 'Религия и духовность: Прочее', 'Religion: Other'),
    ('religion_esoterics', 'religion', 'Эзотерика', 'Esoterics'),
    ('religion_rel', 'religion', 'Религия', 'Religion'),
    ('religion_self', 'religion', 'Самосовершенствование', 'Self-perfection'),
    ('sci_biology', 'science', 'Биология', 'Biology'),
    ('sci_business', 'science', 'Деловая литература', 'Business literature'),
    ('sci_chem', 'science', 'Химия', 'Chemistry'),
    ('sci_culture', 'science', 'Культурология', 'Cultural Science'),
    ('sci_history', 'science', 'История', 'History'),
    ('sci_juris', 'science', 'Юриспруденция', 'Jurisprudence'),
    ('sci_linguistic', 'science', 'Языкознание', 'Linguistics'),
    ('sci_math', 'science', 'Математика', 'Mathematics'),
    ('sci_medicine', 'science', 'Медицина', 'Medicine'),
    ('sci_philosophy', 'science', 'Философия', 'Philosophy'),
    ('sci_phys', 'science', 'Физика', 'Physics'),
    ('sci_politics', 'science', 'Политика', 'Politics'),
    ('sci_psychology', 'science', 'Психология', 'Psychology'),
    ('sci_religion', 'science', 'Религиоведение', 'Religious Studies'),
    ('sci_tech', 'science', 'Технические', 'Technical'),
    ('science', 'science', 'Научно-образовательная: Прочее', 'Misk Science, Education'),
    ('sf', 'sf', 'Научная Фантастика', 'Science Fiction'),
    ('sf_action', 'sf', 'Боевая Фантастика', 'Action SF'),
    ('sf_cyberpunk', 'sf', 'Киберпанк', 'Cyberpunk'),
    ('sf_detective', 'sf', 'Детективная Фантастика', 'Detective SF'),
    ('sf_epic', 'sf', 'Эпическая Фантастика', 'Epic SF'),
    ('sf_fantasy', 'sf', 'Фэнтези', 'Fantasy'),
    ('sf_heroic', 'sf', 'Героическая фантастика', 'Heroic SF'),
    ('sf_history', 'sf', 'Альтернативная история', 'Alternative history'),
    ('sf_horror', 'sf', 'Ужасы и Мистика', 'Horror & Mystic'),
    ('sf_humor', 'sf', 'Юмористическая фантастика', 'Humor SF'),
    ('sf_litrpg', 'sf', 'ЛитРПГ', 'LitRPG'),
    ('sf_social', 'sf', 'Социальная фантастика', 'Social SF'),
    ('sf_space', 'sf', 'Космическая Фантастика', 'Space SF'),
    ('short_story', 'prose', 'Рассказы', 'Short stories'),
    ('sociology_book', 'science', 'Социология', 'Sociology'),
    ('thriller', 'detective', 'Триллеры', 'Thrillers'),
    ('unknown', 'unknown', 'Неизвестный', 'Unknown'),
    ('visual_arts', 'nonfiction', 'Изобразительное искусство', 'Visual arts')
ON CONFLICT (code) DO UPDATE SET section = excluded.section, subsection = excluded.subsection,
    title_en = excluded.title_en;

WITH aliases(code, target) AS (VALUES
    ('accounting', 'sci_business'),
    ('action', 'det_action'),
    ('action sf', 'sf_action'),
    ('adventures for kids', 'child_adv'),
    ('alternative history', 'sf_history'),
    ('anecdote', 'humor_anecdote'),
    ('antique east literature', 'antique_east'),
    ('antique literature', 'antique_ant'),
    ('antique russian literature', 'antique_russian'),
    ('aphorism_quote', 'reference'),
    ('architecture', 'design'),
    ('architecture_book', 'design'),
    ('art', 'design'),
    ('art, design', 'design'),
    ('art_instr', 'design'),
    ('artists', 'design'),
    ('auto_regulations', 'ref_ref'),
    ('banking', 'sci_business'),
    ('beginning_authors', 'prose_contemporary'),
    ('biogr_arts', 'nonf_biography'),
    ('biogr_ethnic', 'nonf_biography'),
    ('biogr_family', 'nonf_biography'),
    ('biogr_historical', 'nonf_biography'),
    ('biogr_leaders', 'nonf_biography'),
    ('biogr_professionals', 'nonf_biography'),
    ('biogr_sports', 'nonf_biography'),
    ('biogr_travel', 'nonf_biography'),
    ('biography', 'nonf_biography'),
    ('biography & memoirs', 'nonf_biography'),
    ('biology', 'sci_biology'),
    ('biz_accounting', 'sci_business'),
    ('biz_beogr', 'nonf_biography'),
    ('biz_careers', 'sci_business'),
    ('biz_economics', 'sci_business'),
    ('biz_finance', 'sci_business'),
    ('biz_international', 'sci_business'),
    ('biz_investing', 'sci_business'),
    ('biz_life', 'sci_business'),
    ('biz_management', 'sci_business'),
    ('biz_personal_fin', 'sci_business'),
    ('biz_professions', 'sci_business'),
    ('biz_ref', 'sci_business'),
    ('biz_sales', 'sci_business'),
    ('biz_small_biz', 'sci_business'),
    ('business literature', 'sci_business'),
    ('chemistry', 'sci_chem'),
    ('child_3', 'child_tale'),
    ('child_4', 'child_prose'),
    ('child_9', 'child_prose'),
    ('child_animals', 'adv_animal'),
    ('child_art', 'children'),
    ('child_characters', 'child_prose'),
    ('child_computers', 'computers'),
    ('child_edu', 'child_education'),
    ('child_history', 'child_prose'),
    ('child_nature', 'child_education'),
    ('child_obsessions', 'children'),
    ('child_people', 'children'),
    ('child_ref', 'children'),
    ('child_religion', 'religion_rel'),
    ('child_series', 'children'),
    ('child_sports', 'children'),
    ('chris_bibles', 'religion_rel'),
    ('chris_catholicism', 'religion_rel'),
    ('chris_clergy', 'religion_rel'),
    ('chris_devotion', 'religion_rel'),
    ('chris_edu', 'religion_rel'),
    ('chris_evangelism', 'religion_rel'),
    ('chris_fiction', 'religion_rel'),
    ('chris_history', 'religion_rel'),
    ('chris_holidays', 'religion_rel'),
    ('chris_jesus', 'religion_rel'),
    ('chris_living', 'religion_rel'),
    ('chris_mormonism', 'religion_rel'),
    ('chris_orthodoxy', 'religion_rel'),
    ('chris_pravoslavie', 'religion_rel'),
    ('chris_protestantism', 'religion_rel'),
    ('chris_ref', 'religion_rel'),
    ('chris_theology', 'religion_rel'),
    ('christianity', 'religion_rel'),
    ('cinema and theatre', 'cinema_theatre'),
    ('classical detective', 'det_classic'),
    ('classics prose', 'prose_classic'),
    ('comp_biz', 'computers'),
    ('comp_cert', 'computers'),
    ('comp_games', 'computers'),
    ('comp_graph', 'computers'),
    ('comp_hardware', 'comp_hard'),
    ('comp_microsoft', 'comp_osnet'),
    ('comp_networking', 'comp_osnet'),
    ('comp_office', 'computers'),
    ('comp_os', 'comp_osnet'),
    ('comp_sci', 'computers'),
    ('comp_software', 'comp_soft'),
    ('compusers', 'computers'),
    ('computers: misk', 'computers'),
    ('contemporary prose', 'prose_contemporary'),
    ('contemporary romance', 'love_contemporary'),
    ('cook_appliances', 'home_cooking'),
    ('cook_art', 'home_cooking'),
    ('cook_baking', 'home_cooking'),
    ('cook_can', 'home_cooking'),
    ('cook_diet', 'home_cooking'),
    ('cook_drink', 'home_cooking'),
    ('cook_gastronomy', 'home_cooking'),
    ('cook_meals', 'home_cooking'),
    ('cook_natura', 'home_cooking'),
    ('cook_outdoor', 'home_cooking'),
    ('cook_pro', 'home_cooking'),
    ('cook_quick', 'home_cooking'),
    ('cook_ref', 'home_cooking'),
    ('cook_regional', 'home_cooking'),
    ('cook_spec', 'home_cooking'),
    ('cook_veget', 'home_cooking'),
    ('cooking', 'home_cooking'),
    ('counterculture', 'prose_counter'),
    ('crime detective', 'det_crime'),
    ('criticism', 'nonf_criticism'),
    ('cultural science', 'sci_culture'),
    ('cyberpunk', 'sf_cyberpunk'),
    ('databases', 'comp_db'),
    ('detective romance', 'love_detective'),
    ('detective sf', 'sf_detective'),
    ('detectives & thrillers', 'child_det'),
    ('dictionaries', 'ref_dict'),
    ('do it yourself', 'home_diy'),
    ('dragon_fantasy', 'sf_fantasy'),
    ('education for kids', 'child_education'),
    ('encyclopedias', 'ref_encyc'),
    ('entert_comics', 'home_entertain'),
    ('entert_games', 'home_entertain'),
    ('entert_humor', 'home_entertain'),
    ('entert_movies', 'home_entertain'),
    ('entert_music', 'home_entertain'),
    ('entert_radio', 'home_entertain'),
    ('entert_tv', 'home_entertain'),
    ('entertaining', 'home_entertain'),
    ('entertainment', 'home_entertain'),
    ('epic sf', 'sf_epic'),
    ('erotica', 'love_erotica'),
    ('erotica, sex', 'home_sex'),
    ('esoterics', 'religion_esoterics'),
    ('espionage detective', 'det_espionage'),
    ('european literature', 'antique_european'),
    ('fairy tales', 'child_tale'),
    ('family', 'home'),
    ('family_activities', 'home'),
    ('family_adoption', 'home'),
    ('family_aging_parents', 'home'),
    ('family_edu', 'home'),
    ('family_fertility', 'home_health'),
    ('family_health', 'home_health'),
    ('family_humor', 'humor'),
    ('family_lit_guide', 'home'),
    ('family_parenting', 'home_health'),
    ('family_pregnancy', 'home_health'),
    ('family_ref', 'reference'),
    ('family_relations', 'home'),
    ('family_special_needs', 'home_health'),
    ('fantasy', 'sf_fantasy'),
    ('fantasy_alt_hist', 'sf_history'),
    ('fantasy_fight', 'sf_heroic'),
    ('fashion', 'design'),
    ('for kids: misk', 'children'),
    ('foreign languages', 'foreign_language'),
    ('foreign_action', 'det_action'),
    ('foreign_adventure', 'adventure'),
    ('foreign_antique', 'antique'),
    ('foreign_business', 'sci_business'),
    ('foreign_children', 'children'),
    ('foreign_comp', 'computers'),
    ('foreign_contemporary', 'prose_contemporary'),
    ('foreign_contemporary_lit', 'prose_contemporary'),
    ('foreign_desc', 'nonfiction'),
    ('foreign_detective', 'detective'),
    ('foreign_dramaturgy', 'dramaturgy'),
    ('foreign_edu', 'science'),
    ('foreign_fantasy', 'sf_fantasy'),
    ('foreign_home', 'home'),
    ('foreign_humor', 'humor'),
    ('foreign_love', 'love_contemporary'),
    ('foreign_novel', 'prose_contemporary'),
    ('foreign_other', 'nonfiction'),
    ('foreign_poetry', 'poetry'),
    ('foreign_prose', 'prose_contemporary'),
    ('foreign_psychology', 'sci_psychology'),
    ('foreign_publicism', 'nonf_publicism'),
    ('foreign_religion', 'religion'),
    ('foreign_sf', 'sf'),
    ('gaming', 'sf'),
    ('garden', 'home_garden'),
    ('gay_biogr', 'nonf_biography'),
    ('gay_mystery', 'sf_horror'),
    ('gay_nonfiction', 'nonfiction'),
    ('gay_parenting', 'home'),
    ('gay_travel', 'adv_geo'),
    ('geo_guides', 'ref_guide'),
    ('geography', 'geography_book'),
    ('global_economy', 'sci_business'),
    ('graph_design', 'design'),
    ('guidebooks', 'ref_guide'),
    ('hard-boiled detective', 'det_hard'),
    ('hardware', 'comp_hard'),
    ('health', 'home_health'),
    ('health_aging', 'sci_medicine'),
    ('health_alt_medicine', 'sci_medicine'),
    ('health_beauty', 'home_health'),
    ('health_cancer', 'sci_medicine'),
    ('health_death', 'home_health'),
    ('health_dideases', 'home_health'),
    ('health_diets', 'home_cooking'),
    ('health_first_aid', 'home_health'),
    ('health_fitness', 'home_health'),
    ('health_men', 'home_health'),
    ('health_mental', 'sci_psychology'),
    ('health_nutrition', 'home_health'),
    ('health_personal', 'home_health'),
    ('health_psy', 'sci_psychology'),
    ('health_recovery', 'home_health'),
    ('health_ref', 'home_health'),
    ('health_self_help', 'home_health'),
    ('health_sex', 'home_sex'),
    ('health_women', 'home_health'),
    ('heroic sf', 'sf_heroic'),
    ('histor_military', 'sci_history'),
    ('historical detective', 'det_history'),
    ('historical fantasy', 'historical_fantasy'),
    ('historical prose', 'prose_history'),
    ('historical romance', 'love_history'),
    ('history_africa', 'sci_history'),
    ('history_america', 'sci_history'),
    ('history_ancient', 'sci_history'),
    ('history_asia', 'sci_history'),
    ('history_australia', 'sci_history'),
    ('history_europe', 'sci_history'),
    ('history_gay', 'nonf_biography'),
    ('history_jewish', 'sci_history'),
    ('history_middle_east', 'sci_history'),
    ('history_military_science', 'sci_history'),
    ('history_russia', 'sci_history'),
    ('history_study', 'sci_history'),
    ('history_usa', 'sci_history'),
    ('history_world', 'sci_history'),
    ('hobbies & crafts', 'home_crafts'),
    ('home: other', 'home'),
    ('home_collect', 'home_crafts'),
    ('home_cottage', 'home'),
    ('home_design', 'home_diy'),
    ('home_expert', 'home_diy'),
    ('home_howto', 'home_diy'),
    ('home_interior_design', 'home_diy'),
    ('home_weddings', 'home'),
    ('horror', 'sf_horror'),
    ('horror & mystic', 'sf_horror'),
    ('horror_antology', 'sf_horror'),
    ('horror_british', 'sf_horror'),
    ('horror_erotic', 'sf_horror'),
    ('horror_fantasy', 'sf_horror'),
    ('horror_ghosts', 'sf_horror'),
    ('horror_graphic', 'sf_horror'),
    ('horror_occult', 'sf_horror'),
    ('horror_ref', 'sf_horror'),
    ('horror_usa', 'sf_horror'),
    ('horror_vampires', 'sf_horror'),
    ('humor prose', 'humor_prose'),
    ('humor sf', 'sf_humor'),
    ('humor verses', 'humor_verse'),
    ('humorous fantasy', 'humor_fantasy'),
    ('humour', 'humor'),
    ('indians', 'adv_indian'),
    ('industries', 'sci_business'),
    ('internet', 'comp_www'),
    ('ironical detective', 'det_irony'),
    ('job_hunting', 'sci_business'),
    ('jurisprudence', 'sci_juris'),
    ('linguistics', 'sci_linguistic'),
    ('lit_rpg', 'sf_litrpg'),
    ('literature', 'prose_classic'),
    ('literature_18', 'prose_classic'),
    ('literature_19', 'prose_classic'),
    ('literature_20', 'prose_classic'),
    ('literature_adv', 'adventure'),
    ('literature_antology', 'prose_classic'),
    ('literature_books', 'prose_classic'),
    ('literature_british', 'prose_classic'),
    ('literature_classics', 'prose_classic'),
    ('literature_critic', 'prose_history'),
    ('literature_drama', 'prose_classic'),
    ('literature_erotica', 'love_erotica'),
    ('literature_essay', 'prose_classic'),
    ('literature_fairy', 'child_tale'),
    ('literature_gay', 'prose_counter'),
    ('literature_history', 'prose_history'),
    ('literature_letters', 'nonf_biography'),
    ('literature_men_advent', 'adventure'),
    ('literature_poetry', 'poetry'),
    ('literature_political', 'prose_contemporary'),
    ('literature_religion', 'religion_rel'),
    ('literature_rus_classic', 'prose_rus_classic'),
    ('literature_rus_classsic', 'prose_rus_classic'),
    ('literature_saga', 'prose_classic'),
    ('literature_sea', 'adv_maritime'),
    ('literature_short', 'prose_classic'),
    ('literature_sports', 'home_sport'),
    ('literature_su_classics', 'prose_su_classics'),
    ('literature_usa', 'prose_classic'),
    ('literature_war', 'prose_contemporary'),
    ('literature_western', 'adv_western'),
    ('literature_women', 'love_contemporary'),
    ('literature_world', 'prose_classic'),
    ('litrpg', 'sf_litrpg'),
    ('magician_book', 'sf_fantasy'),
    ('management', 'sci_business'),
    ('maniacs', 'det_maniac'),
    ('maritime fiction', 'adv_maritime'),
    ('marketing', 'sci_business'),
    ('mathematics', 'sci_math'),
    ('medicine', 'sci_medicine'),
    ('military fiction', 'prose_military'),
    ('military_special', 'nonfiction'),
    ('misk adventures', 'adventure'),
    ('misk humor', 'humor'),
    ('misk nonfiction', 'nonfiction'),
    ('misk references', 'reference'),
    ('misk science, education', 'science'),
    ('music_dancing', 'nonfiction'),
    ('mystery', 'detective'),
    ('myths. legends. epos', 'antique_myths'),
    ('narrative', 'prose_contemporary'),
    ('nature & animals', 'adv_animal'),
    ('newspapers', 'nonf_publicism'),
    ('nonfiction_antropology', 'sci_history'),
    ('nonfiction_avto', 'nonfiction'),
    ('nonfiction_crime', 'nonfiction'),
    ('nonfiction_demography', 'nonfiction'),
    ('nonfiction_edu', 'science'),
    ('nonfiction_emigration', 'nonfiction'),
    ('nonfiction_ethnology', 'science'),
    ('nonfiction_events', 'nonfiction'),
    ('nonfiction_folklor', 'antique_myths'),
    ('nonfiction_gender', 'science'),
    ('nonfiction_gerontology', 'science'),
    ('nonfiction_gov', 'science'),
    ('nonfiction_holidays', 'science'),
    ('nonfiction_hum_geogr', 'science'),
    ('nonfiction_law', 'sci_juris'),
    ('nonfiction_methodology', 'science'),
    ('nonfiction_philantropy', 'nonfiction'),
    ('nonfiction_philosophy', 'sci_philosophy'),
    ('nonfiction_politics', 'nonfiction'),
    ('nonfiction_pop_culture', 'home_entertain'),
    ('nonfiction_pornography', 'home_sex'),
    ('nonfiction_racism', 'nonfiction'),
    ('nonfiction_ref', 'reference'),
    ('nonfiction_research', 'science'),
    ('nonfiction_social_sci', 'science'),
    ('nonfiction_social_work', 'science'),
    ('nonfiction_sociology', 'science'),
    ('nonfiction_spec_group', 'science'),
    ('nonfiction_stat', 'science'),
    ('nonfiction_traditions', 'nonfiction'),
    ('nonfiction_transportation', 'nonfiction'),
    ('nonfiction_true_accounts', 'nonfiction'),
    ('nonfiction_urban', 'nonfiction'),
    ('nonfiction_women', 'nonfiction'),
    ('org_behavior', 'sci_business'),
    ('os & networking', 'comp_osnet'),
    ('other', 'unknown'),
    ('other antique', 'antique'),
    ('outdoors_birdwatching', 'sci_biology'),
    ('outdoors_conservation', 'nonfiction'),
    ('outdoors_ecology', 'sci_biology'),
    ('outdoors_ecosystems', 'sci_biology'),
    ('outdoors_env', 'sci_biology'),
    ('outdoors_fauna', 'sci_biology'),
    ('outdoors_field_guides', 'ref_guide'),
    ('outdoors_flora', 'sci_biology'),
    ('outdoors_hiking', 'home_crafts'),
    ('outdoors_hunt_fish', 'home_crafts'),
    ('outdoors_nature_writing', 'sci_biology'),
    ('outdoors_outdoor_recreation', 'home_sport'),
    ('outdoors_ref', 'sci_biology'),
    ('outdoors_resources', 'science'),
    ('outdoors_survive', 'home_sport'),
    ('outdoors_travel', 'adv_geo'),
    ('paper_work', 'sci_business'),
    ('pedagogy', 'pedagogy_book'),
    ('people', 'nonf_biography'),
    ('performance', 'dramaturgy'),
    ('periodic', 'nonf_publicism'),
    ('personal_finance', 'sci_business'),
    ('pets', 'home_pets'),
    ('philosophy', 'sci_philosophy'),
    ('photography', 'design'),
    ('physics', 'sci_phys'),
    ('police stories', 'det_police'),
    ('political detective', 'det_political'),
    ('politics', 'sci_politics'),
    ('popadancy', 'popadanec'),
    ('popular_business', 'sci_business'),
    ('portal fiction', 'popadanec'),
    ('professional_edu', 'science'),
    ('professional_enginering', 'sci_tech'),
    ('professional_finance', 'sci_business'),
    ('professional_law', 'sci_juris'),
    ('professional_management', 'sci_business'),
    ('professional_medical', 'sci_medicine'),
    ('professional_sci', 'sci_tech'),
    ('programming', 'comp_programming'),
    ('prose for kids', 'child_prose'),
    ('prose_rus_classsic', 'prose_rus_classic'),
    ('psy_alassic', 'sci_psychology'),
    ('psy_childs', 'sci_psychology'),
    ('psy_generic', 'sci_psychology'),
    ('psy_personal', 'sci_psychology'),
    ('psy_sex_and_family', 'sci_psychology'),
    ('psy_social', 'sci_psychology'),
    ('psy_theraphy', 'sci_psychology'),
    ('psychology', 'sci_psychology'),
    ('publicism', 'nonf_publicism'),
    ('real_estate', 'sci_business'),
    ('ref_almanacs', 'ref_ref'),
    ('ref_books', 'reference'),
    ('ref_careers', 'ref_ref'),
    ('ref_catalogs', 'ref_ref'),
    ('ref_cons_guides', 'ref_ref'),
    ('ref_edu', 'sci_business'),
    ('ref_encyclopedia', 'ref_encyc'),
    ('ref_etiquette', 'reference'),
    ('ref_fun', 'reference'),
    ('ref_genealogy', 'sci_history'),
    ('ref_langs', 'reference'),
    ('ref_quotations', 'reference'),
    ('ref_study_guides', 'ref_ref'),
    ('ref_words', 'reference'),
    ('ref_writing', 'prose_contemporary'),
    ('references', 'reference'),
    ('religion: other', 'religion'),
    ('religion_bibles', 'religion_rel'),
    ('religion_buddhism', 'religion'),
    ('religion_earth', 'religion'),
    ('religion_east', 'religion'),
    ('religion_fiction', 'religion_rel'),
    ('religion_hinduism', 'religion'),
    ('religion_islam', 'religion'),
    ('religion_judaism', 'religion'),
    ('religion_new_age', 'religion_rel'),
    ('religion_occult', 'religion_esoterics'),
    ('religion_other', 'religion'),
    ('religion_religious_studies', 'religion_rel'),
    ('religion_spirituality', 'religion_esoterics'),
    ('religious studies', 'sci_religion'),
    ('romance', 'love_contemporary'),
    ('romance_anthologies', 'love_contemporary'),
    ('romance_contemporary', 'love_contemporary'),
    ('romance_fantasy', 'sf_fantasy'),
    ('romance_historical', 'love_history'),
    ('romance_multicultural', 'love_contemporary'),
    ('romance_regency', 'love_history'),
    ('romance_religion', 'religion_rel'),
    ('romance_romantic_suspense', 'love_contemporary'),
    ('romance_series', 'love_contemporary'),
    ('romance_sf', 'sf_fantasy'),
    ('romance_time_travel', 'sf_fantasy'),
    ('romantic fantasy', 'love_fantasy'),
    ('russian classics', 'prose_rus_classic'),
    ('russian_contemporary', 'prose_contemporary'),
    ('russian_fantasy', 'sf_fantasy'),
    ('science fiction', 'sf'),
    ('science fiction for kids', 'child_sf'),
    ('science-fiction romance', 'love_sf'),
    ('science_agri', 'science'),
    ('science_archaeology', 'sci_history'),
    ('science_astronomy', 'science'),
    ('science_behavioral_sciences', 'sci_psychology'),
    ('science_biolog', 'sci_biology'),
    ('science_chemistry', 'sci_chem'),
    ('science_earth', 'science'),
    ('science_eco', 'science'),
    ('science_edu', 'science'),
    ('science_evolution', 'science'),
    ('science_history_philosophy', 'sci_history'),
    ('science_math', 'sci_math'),
    ('science_measurement', 'science'),
    ('science_medicine', 'sci_medicine'),
    ('science_physics', 'sci_phys'),
    ('science_psy', 'sci_psychology'),
    ('science_ref', 'science'),
    ('science_technology', 'sci_tech'),
    ('self-perfection', 'religion_self'),
    ('sf_city', 'city_fantasy'),
    ('sf_cyber_punk', 'sf_cyberpunk'),
    ('sf_popadanec', 'popadanec'),
    ('sf_popadanec_time', 'popadanec'),
    ('sf_writing', 'sf'),
    ('short romance', 'love_short'),
    ('short stories', 'short_story'),
    ('sketch', 'essays'),
    ('small_business', 'sci_business'),
    ('social sf', 'sf_social'),
    ('sociology', 'sociology_book'),
    ('software', 'comp_soft'),
    ('soviet classics', 'prose_su_classics'),
    ('space sf', 'sf_space'),
    ('sport', 'home_sport'),
    ('sports', 'home_sport'),
    ('stock', 'sci_business'),
    ('technical', 'sci_tech'),
    ('teens_beogr', 'nonf_biography'),
    ('teens_health', 'home_sport'),
    ('teens_history', 'child_adv'),
    ('teens_horror', 'sf_horror'),
    ('teens_literature', 'child_prose'),
    ('teens_mysteries', 'sf_detective'),
    ('teens_ref', 'reference'),
    ('teens_religion', 'religion_rel'),
    ('teens_school_sports', 'home_sport'),
    ('teens_series', 'child_adv'),
    ('teens_sf', 'child_sf'),
    ('teens_social', 'sci_psychology'),
    ('teens_tech', 'science'),
    ('thriller_mystery', 'thriller'),
    ('thriller_police', 'det_police'),
    ('thrillers', 'thriller'),
    ('travel', 'adv_geo'),
    ('travel & geography', 'adv_geo'),
    ('travel_africa', 'adv_geo'),
    ('travel_asia', 'adv_geo'),
    ('travel_australia', 'adv_geo'),
    ('travel_canada', 'adv_geo'),
    ('travel_caribbean', 'adv_geo'),
    ('travel_europe', 'adv_geo'),
    ('travel_ex_ussr', 'adv_geo'),
    ('travel_guidebook_series', 'adv_geo'),
    ('travel_lat_am', 'adv_geo'),
    ('travel_middle_east', 'adv_geo'),
    ('travel_polar', 'adv_geo'),
    ('travel_rus', 'adv_geo'),
    ('travel_spec', 'adv_geo'),
    ('travel_usa', 'adv_geo'),
    ('unrecognised', 'unknown'),
    ('unrecognized', 'unknown'),
    ('unsorted', 'unknown'),
    ('upbringing_book', 'child_education'),
    ('urban fantasy', 'city_fantasy'),
    ('vampire_book', 'sf_horror'),
    ('verses', 'child_verse'),
    ('visual arts', 'visual_arts'),
    ('western', 'adv_western'),
    ('women_child', 'home'),
    ('women_divorce', 'home'),
    ('women_domestic', 'home'),
    ('women_single', 'home'),
    ('альтернативная история', 'sf_history'),
    ('анекдоты', 'humor_anecdote'),
    ('античная литература', 'antique_ant'),
    ('базы данных', 'comp_db'),
    ('биографии и мемуары', 'nonf_biography'),
    ('биология', 'sci_biology'),
    ('боевая фантастика', 'sf_action'),
    ('боевики', 'det_action'),
    ('вестерны', 'adv_western'),
    ('военная проза', 'prose_military'),
    ('география', 'geography_book'),
    ('героическая фантастика', 'sf_heroic'),
    ('городское фэнтези', 'city_fantasy'),
    ('деловая литература', 'sci_business'),
    ('детектив', 'detective'),
    ('детективная фантастика', 'sf_detective'),
    ('детская образовательная литература', 'child_education'),
    ('детская проза', 'child_prose'),
    ('детская фантастика', 'child_sf'),
    ('детские остросюжетные', 'child_det'),
    ('детские приключения', 'child_adv'),
    ('детские стихи', 'child_verse'),
    ('детское: прочее', 'children'),
    ('документальное: прочее', 'nonfiction'),
    ('дом и семья: прочее', 'home'),
    ('домашние животные', 'home_pets'),
    ('драматургия', 'dramaturgy'),
    ('древневосточная литература', 'antique_east'),
    ('древнерусская литература', 'antique_russian'),
    ('европейская старинная литература', 'antique_european'),
    ('здоровье', 'home_health'),
    ('изобразительное искусство', 'visual_arts'),
    ('иностранные языки', 'foreign_language'),
    ('интернет', 'comp_www'),
    ('иронический детектив', 'det_irony'),
    ('искусство, дизайн', 'design'),
    ('историческая проза', 'prose_history'),
    ('исторические любовные романы', 'love_history'),
    ('исторические приключения', 'adv_history'),
    ('исторический детектив', 'det_history'),
    ('историческое фэнтези', 'historical_fantasy'),
    ('история', 'sci_history'),
    ('киберпанк', 'sf_cyberpunk'),
    ('кино и театр', 'cinema_theatre'),
    ('классическая проза', 'prose_classic'),
    ('классический детектив', 'det_classic'),
    ('компьютерное железо', 'comp_hard'),
    ('компьютеры: прочее', 'computers'),
    ('контркультура', 'prose_counter'),
    ('короткие любовные романы', 'love_short'),
    ('космическая фантастика', 'sf_space'),
    ('криминальный детектив', 'det_crime'),
    ('критика', 'nonf_criticism'),
    ('крутой детектив', 'det_hard'),
    ('кулинария', 'home_cooking'),
    ('культурология', 'sci_culture'),
    ('литрпг', 'sf_litrpg'),
    ('любовное фэнтези', 'love_fantasy'),
    ('маньяки', 'det_maniac'),
    ('математика', 'sci_math'),
    ('медицина', 'sci_medicine'),
    ('мифы. легенды. эпос', 'antique_myths'),
    ('морские приключения', 'adv_maritime'),
    ('научная фантастика', 'sf'),
    ('научно-образовательная: прочее', 'science'),
    ('неизвестный', 'unknown'),
    ('ос и сети', 'comp_osnet'),
    ('остросюжетные любовные романы', 'love_detective'),
    ('педагогика', 'pedagogy_book'),
    ('политика', 'sci_politics'),
    ('политический детектив', 'det_political'),
    ('полицейский детектив', 'det_police'),
    ('попаданцы', 'popadanec'),
    ('поэзия', 'poetry'),
    ('приключения: индейцы', 'adv_indian'),
    ('приключения: прочее', 'adventure'),
    ('природа и животные', 'adv_animal'),
    ('программирование', 'comp_programming'),
    ('программы', 'comp_soft'),
    ('психология', 'sci_psychology'),
    ('публицистика', 'nonf_publicism'),
    ('путешествия и география', 'adv_geo'),
    ('развлечения', 'home_entertain'),
    ('рассказы', 'short_story'),
    ('религиоведение', 'sci_religion'),
    ('религия', 'religion_rel'),
    ('религия и духовность: прочее', 'religion'),
    ('руководства', 'ref_guide'),
    ('русская классика', 'prose_rus_classic'),
    ('сад и огород', 'home_garden'),
    ('самосовершенствование', 'religion_self'),
    ('сделай сам', 'home_diy'),
    ('сказки', 'child_tale'),
    ('словари', 'ref_dict'),
    ('советская классика', 'prose_su_classics'),
    ('современная проза', 'prose_contemporary'),
    ('современные любовные романы', 'love_contemporary'),
    ('социальная фантастика', 'sf_social'),
    ('социология', 'sociology_book'),
    ('спорт', 'home_sport'),
    ('справочная литература: прочее', 'reference'),
    ('справочники', 'ref_ref'),
    ('старинная литература: прочее', 'antique'),
    ('технические', 'sci_tech'),
    ('триллеры', 'thriller'),
    ('ужасы', 'sf_horror'),
    ('ужасы и мистика', 'sf_horror'),
    ('фантастика', 'sf'),
    ('фантастический любовный роман', 'love_sf'),
    ('фентези', 'sf_fantasy'),
    ('физика', 'sci_phys'),
    ('философия', 'sci_philosophy'),
    ('фэнтези', 'sf_fantasy'),
    ('фэнтэзи', 'sf_fantasy'),
    ('химия', 'sci_chem'),
    ('хобби, ремесла', 'home_crafts'),
    ('шпионский детектив', 'det_espionage'),
    ('эзотерика', 'religion_esoterics'),
    ('экономика', 'economics'),
    ('энциклопедии', 'ref_encyc'),
    ('эпическая фантастика', 'sf_epic'),
    ('эротика', 'love_erotica'),
    ('эротика, секс', 'home_sex'),
    ('эссе', 'essays'),
    ('юмор', 'humor'),
    ('юмор: прочее', 'humor'),
    ('юмористическая проза', 'humor_prose'),
    ('юмористическая фантастика', 'sf_humor'),
    ('юмористические стихи', 'humor_verse'),
    ('юмористическое фэнтези', 'humor_fantasy'),
    ('юриспруденция', 'sci_juris'),
    ('языкознание', 'sci_linguistic')
)
INSERT INTO genre_aliases (code, genre_id)
SELECT a.code, g.id FROM aliases a JOIN genres g ON g.code = a.target;

CREATE TEMP TABLE eopds_legacy_genres AS
-- SQLite lower() only handles ASCII. Normalise Russian labels here as well.
WITH RECURSIVE normalized (id, code, letter) AS (
    SELECT src.id, lower(trim(src.code)), 0 FROM genres src
    WHERE src.title_en = ''
    UNION ALL
    SELECT id, replace(code, substr('АБВГДЕЁЖЗИЙКЛМНОПРСТУФХЦЧШЩЪЫЬЭЮЯ', letter + 1, 1),
        substr('абвгдеёжзийклмнопрстуфхцчшщъыьэюя', letter + 1, 1)), letter + 1
    FROM normalized WHERE letter < 33
)
SELECT src.id, src.code, COALESCE(dst.id, a.genre_id) AS target
FROM normalized src
LEFT JOIN genres dst ON dst.code = src.code AND dst.title_en <> ''
LEFT JOIN genre_aliases a ON a.code = src.code
WHERE src.letter = 33;

INSERT INTO book_genres (book_id, genre_id)
SELECT bg.book_id, lg.target
FROM eopds_legacy_genres lg JOIN book_genres bg ON bg.genre_id = lg.id
WHERE lg.target IS NOT NULL
ON CONFLICT DO NOTHING;

INSERT INTO legacy_book_genres (code, book_id)
SELECT lg.code, bg.book_id
FROM eopds_legacy_genres lg JOIN book_genres bg ON bg.genre_id = lg.id
WHERE lg.target IS NULL AND lg.code <> ''
ON CONFLICT DO NOTHING;

DELETE FROM book_genres WHERE genre_id IN (SELECT id FROM eopds_legacy_genres);
DELETE FROM genres WHERE id IN (SELECT id FROM eopds_legacy_genres);
DROP TABLE eopds_legacy_genres;

DELETE FROM book_genres
WHERE genre_id = (SELECT id FROM genres WHERE code = 'unknown')
    AND EXISTS (SELECT 1 FROM book_genres bg WHERE bg.book_id = book_genres.book_id
        AND bg.genre_id <> book_genres.genre_id);

INSERT INTO book_genres (book_id, genre_id)
SELECT b.id, g.id FROM books b CROSS JOIN genres g
WHERE g.code = 'unknown' AND NOT EXISTS (SELECT 1 FROM book_genres bg WHERE bg.book_id = b.id)
ON CONFLICT DO NOTHING;

-- Из миграции 9: 0009_telegram_notifications.sql
ALTER TABLE dm_notifications ADD COLUMN channel TEXT NOT NULL DEFAULT 'email';
DROP INDEX dm_notifications_pending_uidx;
CREATE UNIQUE INDEX dm_notifications_pending_uidx
    ON dm_notifications (user_id, conversation_id, channel) WHERE sent_at IS NULL;
DROP INDEX dm_notifications_due_idx;
CREATE INDEX dm_notifications_due_idx ON dm_notifications (channel, due_at) WHERE sent_at IS NULL;
ALTER TABLE user_subscriptions ADD COLUMN last_notified_ms BIGINT NOT NULL DEFAULT 0;

-- Из миграции 10: 0010_whatsapp.sql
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

-- Из миграции 11: 0011_opds_format.sql
ALTER TABLE users ADD COLUMN opds_format TEXT NOT NULL DEFAULT ''
    CHECK (opds_format IN ('', 'fb2', 'fb2+zip', 'epub', 'epub2', 'kepub'));

-- Из миграции 12: 0012_library_search.sql
CREATE INDEX IF NOT EXISTS series_search_title_idx ON series (search_title);

-- Из миграции 13: 0013_read_voice.sql
-- Голос серверного синтеза речи, выбранный читателем в профиле.
-- Пусто — голос из настроек сервера (Настройки -> Система -> Озвучка).
ALTER TABLE users ADD COLUMN read_voice TEXT NOT NULL DEFAULT '';
