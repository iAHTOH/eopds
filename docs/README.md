# Документация eopds

Индекс всей документации проекта. Документация — часть Definition of Done:
любая новая функция, команда или API получают страницу здесь, в том же коммите.

## Как читать

- **Пользователям** — [Руководство пользователя](#руководство-пользователя).
- **Администраторам** — [Развёртывание](#развёртывание).
- **Разработчикам** — [Разработка](#разработка).

## Структура

### Обзор
- [architecture.md](architecture.md) — архитектура и раскладка кода (домены, слои, правила).
- [security.md](security.md) — безопасность: CSRF-защита форм, сессии, исключения.
- [versioning.md](versioning.md) — версионирование, схема БД, проверка обновлений.
- [db-schema.md](db-schema.md) — схема БД: таблицы, индексы, миграции (`schema_version`).
- [roadmap.md](roadmap.md) — план развития проекта.

### Развёртывание
- [deploy/docker.md](deploy/docker.md) — запуск в Docker (PostgreSQL и SQLite).
- [deploy/configuration.md](deploy/configuration.md) — все параметры (ENV и config.json).
- [deploy/hnas.md](deploy/hnas.md) — тестовый стенд на NAS: железо, диски, нюансы.
- [deploy/dev-env/README.md](deploy/dev-env/README.md) — образ `dev-env` и OMV-стек.

### Руководство пользователя
- [go/library.md](go/library.md) — веб-библиотека (`/library/*`, алфавитный указатель).
- [go/reader.md](go/reader.md) — онлайн-читалка FB2 (`/library/book/{id}/read`).
- [go/opds.md](go/opds.md) — OPDS-каталог (1.2 Atom и 2.0 JSON), `/opds*`.
- [go/epub.md](go/epub.md) — конвертер FB2→EPUB (2.0/3.0/kepub), `?fmt=`.
- [go/messages.md](go/messages.md) — личные сообщения (`/messages/*`).
- [go/profile-settings.md](go/profile-settings.md) — профиль и «Настройки» (`/settings`).

### Разработка
- [go/README.md](go/README.md) — обзор Go-реализации (сканер, веб, админка, OPDS).
- [go/scanner.md](go/scanner.md) — сканер коллекции (`eopds scan`).
- [go/install.md](go/install.md) — мастер первичной установки (root-админ, БД).
- [go/i18n-themes.md](go/i18n-themes.md) — темы оформления и локализация (ru/en).
- [go/api.md](go/api.md) — HTTP API: маршруты, `/api/health`, `/api/version`, скан.
- [go/updater.md](go/updater.md) — самообновление (Docker OTA и подмена бинарника).
- [go/self-update.md](go/self-update.md) — реализованное самообновление (`/api/admin/update*`, ENV).
- [go/mail.md](go/mail.md) — почта (SMTP), проверка MX, журнал отправок.
- [go/users.md](go/users.md) — управление пользователями и приглашения.
- [go/system-events.md](go/system-events.md) — журнал «Сообщения системы».
- [go/dev-on-nas.md](go/dev-on-nas.md) — разработка в контейнере `dev-env` на NAS.
- [translating.md](translating.md) — как сделать перевод (pull request).
- [contributing.md](contributing.md) — как внести вклад.

### Прочее
- [forum.md](forum.md) — интеграция с форумом eopds.ru (виджеты, источники).

## Правила
- Формат — Markdown (GFM).
- Код и имена — в обратных кавычках.
- Пути к файлам — относительно корня репозитория.
- Язык документации — русский (по умолчанию); переводы — в `docs/<lang>/`.
