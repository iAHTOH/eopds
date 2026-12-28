# HTTP-маршруты

Маршруты регистрируются в [`internal/web/server.go`](../../internal/web/server.go).
Веб-интерфейс использует сессию. OPDS и авторизованные маршруты также
принимают HTTP Basic: для OPDS-приложений берите логин и пароль аккаунта
EOPDS — [OPDS и поиск из читалки](../guide/opds.md). Для изменяющих запросов с сессией передавайте
CSRF-токен из формы через `_csrf` или `X-CSRF-Token`.
[Защита веб-форм](../security.md)

## Состояние сервиса

| Метод и путь | Ответ |
| --- | --- |
| `GET /healthz`, `GET /api/health` | `status`, `version`, `commit`, `built_at`, `instance`, `schema_version`, `db` |
| `GET /api/version` | `version`, `commit`, `built_at`, `go` |

`/healthz` всегда отвечает HTTP 200 после запуска HTTP-сервера. Для проверки
БД смотрите `status`. Возможные значения — `ok`, `no-db` и `error`.
Идентификатор `instance` меняется при перезапуске процесса.

## Руководство

| Метод и путь | Доступ и назначение |
| --- | --- |
| `GET /help` | Публично: карточка руководства и список глав |
| `GET /help/{глава}` | Публично: глава, например `/help/guide/speech` |
| `GET /help/cover/{глава}.svg`, `GET /help/cover/book.svg` | Публично: обложка главы или руководства в SVG |
| `GET /help/img/{файл}` | Публично: картинки из `docs/img` |
| `GET /doc` | Перенаправление на `/help` |

Адреса глав совпадают с путями файлов в `docs`: `guide/speech` — это
`docs/guide/speech.md`. Группы и порядок задаёт `docs/README.md`.

На страницах «Настроек» и в профиле есть ссылка «Подробнее в руководстве»:
она ведёт на нужную главу или раздел. Точки входа размечены в главах явными
якорями `<a id="settings-..."></a>`, поэтому переименование заголовка ссылку
не ломает. Якорь ставится отдельной строкой, а `internal/help` убирает
вокруг него абзац, чтобы он не попадал в аннотацию главы.

## Библиотека и сканирование

| Метод и путь | Доступ и назначение |
| --- | --- |
| `GET /library/search?q=…&by=title` | Поиск по названию. Для `by=author` и `by=series` возвращается HTTP 303 на список авторов или серий |
| `GET /library/suggest?q=…&by=title` | Публичные подсказки, ответ `{"items":[…]}`. Другие значения `by` — `author` и `series` |
| `GET /library/book/{id}/cover` | Публичное изображение, `?size=thumb` для миниатюры; при отсутствии обложки отдаётся штатная заглушка (HTTP 200) |
| `GET /opds/catalogs`, `GET /opds/catalog/{id}`, `GET /opds/catalog/{id}/books` | Дерево каталогов и оригинальные файлы по OPDS 1.2/2.0 |
| `GET /library/book/{id}/download` | Скачивание после входа и проверки ограничений книги |
| `POST /settings/genres` | Администратор или модератор, редактирование справочника жанров |
| `POST /library/book/{id}/genres` | Администратор или модератор, выбрать жанры книги |
| `POST /scan/run` | Администратор, запустить фоновый скан и вернуться в настройки с HTTP 303 |
| `GET /scan/status` | Пользователь после входа, прогресс текущего или последнего скана в процессе |
| `POST /scan/cancel` | Администратор, остановить скан |
| `POST /settings/clear-library` | Администратор, очистить библиотеку в фоне. Требуется `confirm=yes` |
| `GET /settings/clear-status` | Администратор, состояние очистки |

`POST /scan/run` использует сохранённые каталоги, если нет параметров
`path`. Форма также может передать `full=1`, `use_inpx` и
`import_restricted`. Последние два параметра применяются вместе с путями
из формы. Для файлового обхода без принудительного перечитывания значения
`use_inpx=0` и `full=0`.

Снимок `/scan/status` содержит `running`, `has_run`, `started_at`,
`finished_at`, `found`, `parsed`, `created`, `updated`, `errors`, `skipped`,
и при необходимости `cancelled` и `last_error`. Итог сохраняется
в настройке `scan.last`. [Поведение сканера](scanner.md)

## Telegram

| Метод и путь | Назначение |
| --- | --- |
| `POST /settings/telegram` | Администратор проверяет и сохраняет токен бота (`token`) или отключает бота (`disable=1`) |
| `POST /settings/profile/telegram/link` | Создать одноразовую ссылку и перенаправить в Telegram |
| `POST /settings/profile/telegram/unlink` | Удалить привязку или отозвать неиспользованную ссылку |
| `POST /settings/profile/telegram/notifications` | Сохранить выбор уведомлений для привязанного аккаунта |

Все маршруты Telegram требуют входа и CSRF-токена, в том числе при HTTP Basic.
Ссылка действует 10 минут. [Настройка бота](../guide/telegram.md)

## WhatsApp

| Метод и путь | Назначение |
| --- | --- |
| `POST /settings/whatsapp` | Администратор, подключить (`action=pair`) или отключить (`action=logout`) WhatsApp |
| `GET /settings/whatsapp/status`, `GET /settings/whatsapp/qr` | Администратор, состояние устройства и QR-код подключения |
| `POST /settings/profile/whatsapp/link` | Выдать одноразовую ссылку для привязки WhatsApp |
| `POST /settings/profile/whatsapp/unlink` | Отвязать WhatsApp и отключить подписки |
| `POST /settings/profile/whatsapp/notifications` | Сохранить выбор уведомлений для привязанного аккаунта |

Изменяющие маршруты требуют входа и CSRF-токена, в том числе при HTTP Basic.
[Настройка бота WhatsApp](../guide/whatsapp.md)

## Другие разделы

- [OPDS и поиск из читалки](../guide/opds.md)
- [Читалка и сохранение позиции](../guide/reader.md)
- [Управление пользователями](users.md) и [профиль](../guide/profile-settings.md)
- [Личные сообщения](../guide/messages.md) и [события системы](system-events.md)
- [Самообновление и маршруты `/api/admin/update`](self-update.md)
- [Резервное копирование](backup.md): `GET /settings/backup/status` показывает состояние операции администратору
