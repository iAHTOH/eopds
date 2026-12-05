# HTTP API Go-сервиса (`eopds serve`)

Базовый префикс API: `/api`. Все ответы API — JSON (`application/json`).
Аутентификация для admin-API — в разработке (см. roadmap); публичные
read-only эндпоинты доступны без неё.

## CSRF-защита форм

Все изменяющие запросы (`POST`) требуют CSRF-токен — иначе `403`. Схема —
**double-submit cookie** с привязкой токена к пользователю:

- при показе страницы выдаётся cookie `eopds_csrf` (`HttpOnly`, `SameSite=Lax`,
  `Secure` при HTTPS; сессионная) и в форму вставляется скрытое поле
  `_csrf` с тем же токеном;
- для `fetch`/JS токен берётся со страницы и передаётся либо полем `_csrf`,
  либо заголовком `X-CSRF-Token`;
- запрос без cookie, без токена или с чужим токеном → `403` и запись
  в лог сервиса (`csrf: токен не совпал`);
- `GET`/`HEAD`/`OPTIONS` не проверяются.

Исключения:
- **HTTP Basic** (`Authorization: Basic …`) — запросы OPDS-клиентов и
  скриптов: браузер не отправляет Basic автоматически, CSRF к ним неприменим;
- `POST /install` — мастер установки (пользователей ещё нет).

Любая новая форма обязана содержать `{{csrfField}}`, а новый JS-запрос —
заголовок `X-CSRF-Token` или поле `_csrf`. Подробнее — [../security.md](../security.md).

## UI-маршруты (HTML)

| Метод | Путь | Назначение |
|---|---|---|
| GET | `/` | главная админки (если не установлено → редирект на `/install`) |
| GET | `/install` | мастер первичной установки ([install.md](install.md)) |
| POST | `/install` | обработка формы установки; успех → `303` на `/` |
| GET | `/healthz` | простой алиас `/api/health` |
| GET | `/library/book/{id}/cover` | обложка книги (image/*, `200`/`404`), кэш `/config/covers` |
| GET | `/library/book/{id}/download` | скачивание файла книги; `?fmt=epub\|epub3\|epub2\|kepub` — конвертация FB2→EPUB ([epub.md](epub.md)), `fb2+zip` — ZIP; только авторизованным |
| GET | `/library/book/{id}/read` | страница онлайн-читалки FB2 ([reader.md](reader.md)) |
| GET | `/library/book/{id}/html` | тело книги, отрендеренное в HTML-фрагмент ([reader.md](reader.md)) |
| POST | `/library/book/{id}/progress` | сохранение позиции чтения, `204` ([reader.md](reader.md)) |
| POST | `/settings/clear-library` | очистка библиотеки (admin); `confirm=yes` → `303` |
| POST | `/scan/run` | запуск сканирования в фоне (admin); сразу `303` на `/settings?sec=scan#run`; `full=1` — полный перескан |
| GET | `/scan/status` | JSON-статус фонового сканирования (для поллинга) |
| GET | `/settings?sec=scan` | раздел настроек «Сканирование» (каталоги, прогресс/итог, запуск, опасная зона) — admin |
| GET | `/settings?sec=mail` | раздел настроек «Почта (SMTP)»: соединение, отправитель, ссылки в письмах, проверка, журнал отправок — admin ([mail.md](mail.md)) |
| POST | `/settings/mail` | сохранить настройки SMTP и публичный адрес (`public_url`); пустой пароль — не менять, `-` — очистить; → `/settings?sec=mail#smtp` с `flash=saved` или `err=<код>` (`err=public_url` дополнительно несёт `pu=<введённое>`) |
| POST | `/settings/mail/verify` | проверить соединение и вход в SMTP без отправки письма → `flash=verified` / `flash=verify_failed` |
| POST | `/settings/mail/test` | тестовое письмо на `to` (с проверкой адреса) → `flash=test_queued` или `err=mail.check.*` |
| POST | `/settings/mail/clear` | очистить журнал отправок → `flash=log_cleared` |
| GET | `/settings?sec=users` | раздел «Пользователи»: список, создание, приглашение — moderator+ ([users.md](users.md)) |
| POST | `/settings/users/create` | создать пользователя (`username`, `email`, `role`); пароль генерируется и показывается один раз |
| POST | `/settings/users/{id}/role` | сменить роль (`role` = `reader`/`moderator`) — только admin; `role=admin` отклоняется |
| POST | `/settings/users/{id}/active` | вкл/выкл (`active=1\|0`) — moderator+ (только читателей для модератора) |
| POST | `/settings/users/{id}/password` | сгенерировать новый пароль; отзывает сессии пользователя — moderator+ |
| POST | `/settings/users/{id}/delete` | удалить (`confirm=yes`) — только admin |
| POST | `/settings/users/invite` | отправить приглашение (`email`, `role`) — moderator+ |
| GET | `/login` | форма входа; при настроенной почте — ссылка «Забыли пароль?»; `?reset=1` — сообщение об успешном сбросе |
| GET | `/reset` | форма запроса сброса пароля ([mail.md](mail.md#сброс-пароля-по-почте)) |
| POST | `/reset` | `email=<адрес>`; всегда `303` на `/reset?sent=1` (не раскрывает наличие адреса) |
| GET | `/reset/confirm?token=...` | форма нового пароля; неверный/просроченный/использованный токен → `400` |
| POST | `/reset/confirm` | `token`, `password`, `password2` (мин. 8 символов); успех → `303` на `/login?reset=1` |
| GET | `/verify?token=...` | подтверждение адреса почты по ссылке из письма, без входа; `200` — подтверждён (`verify.done`/`verify.already`), `400` — ссылка недействительна (`verify.bad_token`) или адрес сменён (`verify.email_changed`). См. [mail.md](mail.md#подтверждение-адреса-e-mail) |
| GET | `/invite?token=...` | форма регистрации по приглашению (без входа); неверный/просроченный токен → `400`. См. [users.md](users.md) |
| POST | `/invite` | `token`, `username`, `password`, `password2` (мин. 8 символов); успех → `303` на `/login?invited=1` |
| GET | `/dashboard` | дашборд; блок «Сообщения системы» — для admin/root и moderator ([system-events.md](system-events.md)) |
| GET | `/dashboard/popular` | «Популярные книги»: по скачиваниям/рейтингу, постранично, с сортировкой (`?by=downloads\|rating&page=&sort=desc\|asc`) — для авторизованных |
| GET | `/dashboard/events/download` | скачать журнал сообщений системы (`.log`, до `events.max_rows` строк); admin/root, moderator |
| GET | `/library/suggest` | JSON-подсказки живого поиска (`?q=&by=title\|author\|series`) |
| GET | `/library/new` | новые поступления (книги по `id` DESC, постранично) |
| GET | `/library/shelf` | книжная полка пользователя |
| POST | `/library/shelf/{id}/remove` | убрать книгу с полки (`303` назад) |
| GET | `/opds*` | OPDS-каталог (1.2 Atom / 2.0 JSON), публичный — [opds.md](opds.md) |

Коды `err` при сохранении почты (`POST /settings/mail`): `host`, `port`,
`security`, `from_empty`, `from`, `reply_to`, `nocrypt` (пароль без шифрования),
`public_url` (некорректный публичный адрес; рядом параметр `pu` — введённое
значение для возврата в форму), `invalid`. Ответ — `303` (PRG) на страницу
раздела с сообщением на языке интерфейса.

## `GET /scan/status`

Статус фонового сканирования (опрос для плашки прогресса в разделе
`/settings?sec=scan`).
Требует авторизации (`eopds_session`). Ответ — всегда `200` JSON.

```json
{
  "running": true,
  "started_at": "2026-11-20T11:37:02Z",
  "found": 4502,
  "parsed": 4502,
  "created": 4502,
  "updated": 0,
  "errors": 0,
  "skipped": 0,
  "has_run": true
}
```

| Поле | Тип | Описание |
|---|---|---|
| `running` | bool | идёт ли скан прямо сейчас |
| `started_at` | string | старт текущего/последнего скана (RFC3339, UTC) |
| `finished_at` | string | завершение последнего скана (только после окончания) |
| `found` | int | найдено книг |
| `parsed` | int | успешно импортировано |
| `created` / `updated` | int | добавлено / обновлено |
| `errors` | int | ошибок импорта (парсинг + запись в БД) |
| `skipped` | int | файлов/архивов пропущено как неизменившиеся (инкрементальный скан) |
| `has_run` | bool | было ли хотя бы одно сканирование (с текущего запуска процесса) |
| `last_error` | string | текст ошибки запуска, если скан упал |

**Пример:** `GET /scan/status`

> Состояние хранится в памяти процесса (`scanState`). После перезапуска
> сервиса `running=false` до следующего запуска; итог прошлого скана доступен
> на дашборде (`scan.last` в настройках).

## `POST /scan/run`

Запуск сканирования в фоне (только admin). Сразу отвечает `303` на
`/settings?sec=scan#run`; прогресс опрашивается через `/scan/status`.

Параметры формы (application/x-www-form-urlencoded):

| Параметр | Значение | Описание |
|---|---|---|
| `full` | `1` | полный перескан: игнорировать отпечатки и перечитать все файлы |

Без `full` работает **инкрементальный скан**: файлы и ZIP-архивы, чьи
размер и `mtime` не изменились с прошлого прочитанного скана (таблица
`scan_files`), не парсятся повторно — они учитываются в `skipped`. Новые
и изменённые файлы обрабатываются как обычно. `FullRescan` (`full=1`)
полезен после ручной правки БД или если есть подозрение, что файлы
изменились в обход `mtime`.

Если скан уже идёт — запуск игнорируется (повторный `303`, статус `running=true`).

## `GET /api/health`

Состояние сервиса (алиас: `GET /healthz`).

```json
{
  "status": "ok",
  "version": "0.67.3",
  "commit": "abc1234",
  "built_at": "2026-01-16T10:00:00Z",
  "schema_version": 12,
  "db": "postgres"
}
```

`status`: `ok` (сервис и БД доступны) | `no-db` (хранилище не открыто) |
`error` (ошибка соединения с БД). `schema_version` — фактическая версия схемы
в БД (при ошибке чтения — `0`).

## `GET /api/version`

Версия и сведения о сборке.

```json
{
  "version": "0.67.3",
  "commit": "abc1234",
  "built_at": "2026-01-16T10:00:00Z",
  "go": "go1.23.4"
}
```

## `GET /api/upgrade-check`

> **Статус: не реализовано в Go-версии.** Эндпоинт есть в Python-версии,
> при переходе на Go не перенесён (пакет `internal/upgrade` отсутствует),
> сейчас отвечает `404`. Контракт сохранён ниже для будущей реализации —
> см. [../roadmap.md](../roadmap.md) и [../versioning.md](../versioning.md).

Проверка наличия новой версии (кэшируется, таймаут 3с).
Источник — `EOPDS_UPDATE_SOURCE`. Подробнее — [../versioning.md](../versioning.md).

```json
{
  "current": "0.47.0",
  "latest": "0.48.0",
  "update_available": true,
  "url": "https://eopds.ru/topic/5/release-notes",
  "checked_at": "2026-01-16T10:00:00Z"
}
```

## `GET /api/admin/update`

> Самообновление — см. [self-update.md](self-update.md).

Снимок состояния апдейтера. Только `admin` (иначе `403`).

```json
{
  "current_version": "0.68.6",
  "latest_version": "0.69.0",
  "update_available": true,
  "in_container": false,
  "can_self_update": true,
  "release_url": "https://github.com/iAHTOH/eopds/releases/tag/v0.69.0",
  "release_notes": "… (тело релиза вместе с футером GoReleaser)",
  "changelog": "… (то же без футера)",
  "recent_releases": [{ "version": "0.69.0", "notes": "…", "published_at": "…" }],
  "last_checked_at": "2026-02-01T10:00:00Z"
}
```

`recent_releases` — до 8 последних релизов (для панели «Что нового»), кэш
обновляется при каждой успешной проверке. Подробнее — [self-update.md](self-update.md).

При `EOPDS_UPDATE_CHECK_INTERVAL=0` — `{"current_version": "…", "enabled": false, "can_self_update": false, "in_container": false}`.

## `POST /api/admin/update/check`

Принудительная проверка релизов (таймаут 30 с). Только `admin`, с CSRF-токеном.

| Код | Тело |
|---|---|
| `200` | снимок статуса (как у `GET`) |
| `409` | `{"error": "update already in progress"}` |
| `502` | `{"error": "…", …статус}` — ошибка GitHub |

## `POST /api/admin/update/apply`

Скачивание, проверка SHA-256 и подмена бинарника с перезапуском. Только `admin`.

| Код | Смысл |
|---|---|
| `202` | `{"status": "restarting"}` — обновление применено (в контейнере с OTA — `{"status":"restarting","mode":"docker"}`) |
| `400` | подмена невозможна (контейнер без OTA / нет прав на запись / локальный образ / нет сокета) |
| `409` | обновления нет / уже идёт обновление |
| `500` | ошибка скачивания, проверки суммы или запуска helper'а |

## `GET /library/suggest`

Подсказки живого поиска для веб-библиотеки (используется фронтендом строки поиска).

**Параметры запроса:**

| Параметр | Тип | Описание |
|---|---|---|
| `q` | string | строка поиска; короче 2 символов → пустой `items` |
| `by` | string | `title` (по названию, по умолчанию), `author` (по автору), `series` (по серии) |

**Коды ответов:** `200` — всегда (при ошибке БД — `500`).

**Пример:** `GET /library/suggest?q=анна&by=title`

```json
{"items":[
  {"id":11364,"title":"Анна Каренина","authors":["Лев Толстой"],
   "annotation":"«Анна Каренина» — …","format":"fb2"}
]}
```

Аннотация обрезается до 240 символов. Обложка — отдельным запросом
`/library/book/{id}/cover`.

## `GET /library/book/{id}/download`

Скачивание файла книги. **Требует авторизации** (гость → `303` на `/login`).
Ответ — файл (`Content-Disposition: attachment`), не JSON.

**Параметры:**

| Параметр | Тип | Описание |
|---|---|---|
| `id` | path | id книги |
| `fmt` | query | пусто/`<исходный>` — как есть; `fb2+zip` — ZIP «на лету»; прочие форматы (конвертация) → `404` |

**Коды ответов:**

| Код | Значение |
|---|---|
| 200 | файл отдан |
| 303 | гость → редирект на `/login` |
| 404 | книга не найдена, файл отсутствует или формат пока не поддерживается |

**Заголовки ответа:** `Content-Type` по формату (`application/x-fictionbook+xml`,
`application/epub+zip`, `application/zip`, …), `Content-Length` (если известен),
`Content-Disposition: attachment; filename*=UTF-8''<name>`.

**Побочный эффект:** для авторизованного пользователя книга добавляется на его
полку (`bookshelf`, обновляется `last_read_at`) и учитывается в популярности —
в `downloads` создаётся одна строка на пару (книга, пользователь); повторное
скачивание той же книги дубль не создаёт.

## `GET /api/forum/latest-topics`

> **Статус: не реализовано в Go-версии.** При переходе на Go пакет
> `internal/forum` не перенесён, эндпоинт отвечает `404`. Контракт сохранён
> для будущей реализации — см. [../roadmap.md](../roadmap.md).

Последние темы форума (кэш, таймаут 3с). Источник — `EOPDS_FORUM_SOURCE`.
Формат источника — [../forum.md](../forum.md).

```json
{
  "topics": [
    {
      "title": "Установка Easy OPDS через docker-compose",
      "url": "https://eopds.ru/topic/4/...",
      "category": "Техподдержка",
      "replies": 0,
      "last_post_at": "2026-01-12T08:30:00Z"
    }
  ]
}
```

При недоступности источника — `200` с пустым массивом или `503`
(поведение уточняется; UI скрывает блок при пустом ответе).
## `GET /dashboard/popular`
Страница «Популярные книги» (только для авторизованных). Список книг по
критерию популярности, постранично (по 60), с сортировкой. На дашборде
(`/dashboard`) тот же набор показывается кратко — по 3 книги в двух колонках
с заголовками-ссылками на эту страницу.

**Параметры запроса:**

| Параметр | Значения | По умолчанию | Смысл |
|---|---|---|---|
| `by` | `downloads` \| `rating` | `downloads` | критерий: популярность (уникальные читатели) / средняя оценка |
| `page` | ≥1 | `1` | страница |
| `sort` | `desc` \| `asc` | `desc` | направление (убывание/возрастание) |

**Поведение:**
- `by=downloads` — книги, которые хотя бы раз скачали или открыли в читалке;
  сортировка по числу **уникальных пользователей** (`COUNT(DISTINCT user_id)` +
  анонимные события). Повторы (скачал + прочитал, или несколько раз) не
  завышают популярность — одна строка на пару (книга, пользователь) в
  `downloads` (миграция 7);
- `by=rating` — книги, у которых есть хотя бы одна оценка (`book_ratings`),
  сортировка по средней оценке, затем по числу оценок.

> «Читать» (`GET /library/book/{id}/read`) тоже учитывается в популярности
> (`downloads.format='read'`), а OPDS-скачивание — через `/download`.

**Ответ:** HTML-страница со списком книг и пагинацией (как
[`/library/new`](library.md)). Прочие query-параметры сохраняются в ссылках
пагинации.

## `GET /dashboard/events/download`

Скачивание журнала сообщений системы (дашборд). Доступно только
**admin/root** и **moderator**; для остальных — `403`. Подробности, категории
событий и формат — [system-events.md](system-events.md).

**Параметры:** `lang` (query, необязательный) — язык строк (`ru`/`en`), по
умолчанию — язык интерфейса/сессии.

**Ответ:** `200` — `text/plain; charset=utf-8`, файл
`system-events-YYYYMMDD-HHMMSS.log`, одна строка на событие:
`2026-11-22 16:43:24 [инфо] администратор admin — скачал книгу «Маугли»`.
Строк — не больше `events.max_rows` (см. настройки).

**Коды ответов:** `200` — файл; `403` — недостаточно прав; `500` — ошибка БД.

## Коды ответов

| Код | Значение |
|---|---|
| 200 | OK |
| 303 | Перенаправление (после успешного POST, для гостей) |
| 403 | Токен CSRF отсутствует/не совпал, либо недостаточно прав |
| 404 | Не найдено / не поддерживается |
| 503 | Источник временно недоступен (для внешних источников) |
| 500 | Внутренняя ошибка |
