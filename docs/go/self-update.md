# Самообновление (self-update)

Встроенное обновление eopds до новой версии из GitHub Releases: фоновая
проверка, раздел **«Настройки → Обновления»** и HTTP API для администратора.

Реализовано на библиотеке [`github.com/iAHTOH/go-selfupdater`](https://github.com/iAHTOH/go-selfupdater).
Библиотека ничего не знает о бизнес-логике eopds; вся интеграция — в
`internal/admin/update.go` и `internal/admin/settings_update.go`.

> Статус: **этап 2** — реализована и Docker OTA (обновление контейнера из
> веб-интерфейса).

## Два режима работы

Режим определяется автоматически при старте сервиса:

| Режим | Признак | Что доступно |
|---|---|---|
| **Бинарник** (systemd / ручной запуск) | не в контейнере и исполняемый файл доступен на запись | проверка + подмена бинарника и перезапуск из UI |
| **Контейнер + OTA** | в контейнере, Docker-сокет смонтирован, id контейнера определён | проверка + обновление контейнера из UI |
| **Контейнер** | в контейнере, но сокет недоступен | только проверка; в UI — команда для обновления образа |
| **Только чтение** | не в контейнере, но бинарник/каталог недоступны на запись | только проверка; замена файла вручную |

Признак «в контейнере» можно форсировать переменной `IN_CONTAINER=1`.

### Docker OTA (обновление контейнера)

Когда в контейнер смонтирован Docker-сокет, кнопка «Обновить и
перезапустить» выполняет OTA вместо подмены бинарника:

1. По меткам compose (`com.docker.compose.project`, `service`,
   `config_files`, `working_dir`) и метке `com.docker.compose.image`
   определяется проект, сервис и целевой образ.
2. Запускается **helper-контейнер** из `docker:cli` (переопределяется
   `EOPDS_UPDATE_DOCKER_IMAGE`). Если образа нет локально, он сначала
   скачивается через Docker API (`POST /images/create`) — Engine API при
   `create` образ не тянет, иначе была бы ошибка «404 No such image».
   Ему монтируется Docker-сокет, каталог
   проекта (`/workspace`) и каталог конфигурации.
3. Helper выполняет `docker compose -f <file> pull <service>` и
   `docker compose -f <file> up -d --no-deps <service>`.
4. Перед пересозданием helper пишет в каталог конфигурации `.ota-status` =
   `prepared`; наш процесс по нему останавливает обслуживание БД и
   закрывает соединения. После успешного `up` — `done`, при ошибке —
   `failed` (с хвостом журнала в `.ota-helper.log`).

Требования:

- Процесс в контейнере работает от непривилегированного пользователя
  (UID 1000), а `/var/run/docker.sock` принадлежит root:docker. Нужно
  добавить группу docker в контейнер (`group_add` в compose) — иначе сокет
  будет недоступен, и режим останется «Контейнер» (ручное обновление).
- Сокет монтируется (`- /var/run/docker.sock:/var/run/docker.sock`).
- Команда должна запускаться через Docker API; клиент реализован на stdlib
  (без docker CLI внутри образа eopds).
- Локально собранный образ без репозитория (нет метки `compose.image` или
  имя без репозитория) — `pull` не поможет: UI сообщает
  «образ собран локально».
- Отключить OTA: `EOPDS_UPDATE_DOCKER=0`.

Пример compose:

```yaml
services:
  eopds:
    image: ghcr.io/iahtoh/eopds:latest
    group_add: ["982"]          # GID группы docker (getent group docker)
    volumes:
      - /docker/eopds_test:/config
      - /var/run/docker.sock:/var/run/docker.sock
```

Подмена бинарника (Linux): библиотека создаёт временный файл рядом с
исполняемым и переименовывает его поверх оригинала (работающий файл нельзя
перезаписать напрямую — `ETXTBSY`). Поэтому требуется запись **в каталог
бинарника**. Проверка подписи: SHA-256 из `checksums.txt` релиза.

## Конфигурация (ENV)

| Переменная | Значения | По умолчанию | Описание |
|---|---|---|---|
| `EOPDS_UPDATE_CHECK_INTERVAL` | duration (`6h`, `30m`) или `0` | `6h` | Период фоновой проверки; `0` полностью отключает самообновление |
| `EOPDS_UPDATE_PRERELEASE` | `true` / `false` | `false` | Учитывать пре-релизы при поиске последней версии |
| `EOPDS_GITHUB_TOKEN` | строка | — | PAT для GitHub API: повышает лимит запросов, нужен для приватного репозитория |
| `EOPDS_UPDATE_DOCKER` | `0` / `1` | `1` | `0` отключает Docker OTA (только проверка в контейнере) |
| `EOPDS_UPDATE_DOCKER_IMAGE` | образ | `docker:cli` | образ helper-контейнера для OTA |
| `DOCKER_HOST` | `unix:///path` / `tcp://host:port` | `unix:///var/run/docker.sock` | адрес Docker API для OTA |
| `EOPDS_SELF_CONTAINER_ID` | id | — | явно задать id своего контейнера (для нестандартных hostname) |

Репозиторий и префикс ассетов заданы в коде (`iAHTOH/eopds`, префикс
`eopds` — файлы вида `eopds_<версия>_<os>_<arch>.tar.gz`).

Если `EOPDS_UPDATE_CHECK_INTERVAL=0`, апдейтер не создаётся: фоновых
проверок нет, `GET /api/admin/update` отдаёт `enabled: false`, а POST-действия
возвращают `409`.

## Фоновая проверка

- Первая проверка — через 10 секунд после старта (не конкурирует с
  миграциями/сканом), далее — каждые `EOPDS_UPDATE_CHECK_INTERVAL`.
- Единичная проверка ограничена периодом интервала: зависший запрос к
  GitHub не блокирует цикл.
- При обнаружении новой версии в **журнал сообщений системы** пишется
  событие `update.available` (`args: version`).
- При успешном применении — событие `update.applied` (`args: version`).

## Раздел «Настройки → Обновления»

Доступен только **admin (root)** (`/settings?sec=updates`).

Показывает: текущую версию, последнюю найденную, время последней проверки,
режим (обновление из интерфейса / контейнер / только вручную), ошибку
последней проверки и примечания к релизу.

Действия:

- **Проверить обновления** — `POST /settings/update/check`, результат через
  `?upd=<код>`;
- **Обновить и перезапустить** — только в режиме «бинарник» и при наличии
  новой версии: `POST /settings/update/apply`. После подмены бинарника
  процесс перезапускается (`exec(2)`, тот же PID — удобно для systemd),
  страница опрашивает `/api/health` и перезагружается, когда сервис поднялся.

Коды результата (`?upd=`): `found`, `latest`, `applied`, `disabled`,
`in_container`, `not_writable`, `no_update`, `busy`, `failed`.

Перед перезапуском выполняется хук `BeforeRestart`: останавливается фоновое
обслуживание БД и закрывается пул соединений.

## HTTP API

Все эндпоинты — только для `admin` (иначе `403`); POST требует CSRF-токен
(см. [../security.md](../security.md)) — либо HTTP Basic, который исключён из
CSRF-проверки.

### `GET /api/admin/update`

Снимок состояния апдейтера.

```json
{
  "current_version": "0.68.6",
  "latest_version": "0.69.0",
  "update_available": true,
  "in_container": false,
  "can_self_update": true,
  "release_url": "https://github.com/iAHTOH/eopds/releases/tag/v0.69.0",
  "release_notes": "…",
  "changelog": "…",
  "recent_releases": [
    { "version": "0.69.0", "url": "…", "notes": "…", "published_at": "2026-02-01T09:00:00Z" },
    { "version": "0.68.6", "url": "…", "notes": "…", "published_at": "2026-01-20T09:00:00Z" }
  ],
  "last_checked_at": "2026-02-01T10:00:00Z"
}
```

- `release_notes` — тело релиза как есть (GoReleaser добавляет в конец футер
  с инструкциями по обновлению);
- `changelog` — тело релиза, подготовленное для показа: без футера
  GoReleaser (всё после `────────────`), без markdown-заголовков
  (`## Changelog` и т.п.), без хешей коммитов, merge-коммитов и
  release/chore-шума. Маркеры списков сохраняются. Правила чистки живут в
  `go-selfupdater` (`FormatChangelog` / `ChangelogOptions`) и настраиваются;
- `recent_releases` — до 8 последних релизов (без черновиков и, если не
  разрешены, без пре-релизов). Кэш наполняется тем же запросом, которым
  определяется последняя версия, — лишних обращений к GitHub API нет.

В разделе «Настройки → Обновления» эти данные показываются в панели
**«Что нового»** (обычная кнопка-переключатель рядом с «Проверить
обновления»): по одному блоку на версию, текст переносится и не вылезает за
границы карточки.

В контейнере с OTA в ответ добавляются `update_mode: "docker"` и `ota` —
текущая фаза операции:

```json
{
  "current_version": "0.69.0",
  "latest_version": "0.70.0",
  "update_available": true,
  "in_container": true,
  "can_self_update": true,
  "update_mode": "docker",
  "ota": { "phase": "starting" }
}
```

`ota.phase`: `idle` | `starting` | `prepared` | `done` | `failed`
(+ `message` с хвостом журнала при ошибке).

При отключённой проверке (`EOPDS_UPDATE_CHECK_INTERVAL=0`):

```json
{ "current_version": "0.68.6", "enabled": false, "can_self_update": false, "in_container": false }
```

### `POST /api/admin/update/check`

Принудительная проверка (таймаут 30 с), возвращает тот же снимок статуса.

| Код | Смысл |
|---|---|
| `200` | проверка выполнена |
| `409` | уже идёт другая проверка/обновление (`error`) |
| `502` | ошибка обращения к GitHub (`status` + `error`) |

### `POST /api/admin/update/apply`

Скачивает, проверяет контрольную сумму и применяет обновление (таймаут
10 минут), затем планирует перезапуск. В контейнере с OTA запускает
helper и возвращает `202 {"status":"restarting","mode":"docker"}`.

| Код | Смысл |
|---|---|
| `202` | обновление применено (или запущен helper OTA), процесс перезапускается |
| `400` | подмена невозможна: бинарник только для чтения / локальный образ / сокет недоступен |
| `409` | обновления нет или уже идёт обновление |
| `500` | ошибка скачивания/проверки или запуска helper'а |

Пример (curl с Basic-аутентификацией):

```bash
curl -u admin:password -X POST https://library.example.com/api/admin/update/check
curl -u admin:password -X POST https://library.example.com/api/admin/update/apply
```

## Docker

В контейнере **с** смонтированным Docker-сокетом доступно обновление из
интерфейса (см. «Docker OTA» выше). Без сокета обновление — на хосте:

```bash
docker compose pull && docker compose up -d
```

Раздел «Обновления» в этом случае напоминает об этой команде.

## Внутренняя реализация

- `internal/admin/update.go` — создание апдейтера, запуск фоновой проверки,
  хуки (`OnUpdateAvailable`, `BeforeRestart`), API-хендлеры.
- `internal/admin/update_docker.go` — Docker OTA: минимальный клиент Docker
  API на stdlib (версия, inspect, создание/запуск/удаление контейнера),
  разбор окружения compose, helper-скрипт, протокол статуса.
- `internal/admin/settings_update.go` — данные раздела настроек и обработчики
  кнопок «Проверить» / «Обновить».
- `internal/admin/templates/settings.html` → `settings_updates`.
- `internal/config/config.go` — `UpdateCheckInterval`, `UpdatePrerelease`,
  `GitHubToken` (разбор ENV в `applyUpdateEnv`).
- `cmd/eopds/main.go` — `srv.StartUpdater(ctx)`.
