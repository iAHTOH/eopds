# Самообновление (in-place self-update)

> **Статус: запланировано, обязательный пункт первого релиза `v1.0.0`.**
> Реализуем по образцу [0xJacky/nginx-ui](https://github.com/0xJacky/nginx-ui)
> (пакет `internal/upgrader` + `internal/docker` + `internal/version`) —
> эталонное поведение «работает и в Docker, и на хосте».
>
> **Важно:** реализовывать уже в **новом репозитории** `github.com/iAHTOH/eopds`
> (см. [migration.md](../migration.md)) — updater завязан на `owner/repo` и
> GitHub Releases, поэтому переносить его в старом форке не имеет смысла.

## Что умеет nginx-ui (изученная модель)

Две ветки обновления, выбор — по признаку «запущены в контейнере»:

- **Docker-ветка** (`internal/docker/ota.go`): `docker pull` нового образа,
  затем OTA-перезапуск контейнера через Docker API в 3 шага.
- **Binary-ветка** (`internal/upgrader/binary.go`): скачать релизный архив с
  GitHub, проверить подпись/дайджест, атомарно подменить бинарник
  (`github.com/minio/selfupdate`) и перезапустить процесс.

Плюс общий слой `internal/version` (проверка релизов) и `internal/upgrader`
(скачивание, верификация, прогресс). UI — кнопка «Проверить обновления» в
настройках + автоматическая проверка и индикатор в правом верхнем углу.

## Как определяем режим (Docker / binary)

Как в `internal/docker/container_id.go` — читаем `/proc/self/mountinfo` и ищем
`/var/lib/docker/containers/<64-hex>/`. Если нашли — **мы в Docker**.
Дополнительно — флаг окружения/файла (`/.dockerenv`) и (у нас) признак
официального образа. Результат: `InDocker bool`.

- `InDocker == true` → Docker-ветка OTA.
- `InDocker == false` → binary-ветка (systemd / ручной запуск).

## Источник релизов (`internal/version`)

- GitHub API: `https://api.github.com/repos/iAHTOH/eopds/releases/latest`
  (stable) и `/releases` (выбор prerelease — при необходимости).
- Модель `TRelease`: `tag_name`, `name`, `published_at`, `body` (release notes),
  `prerelease`, `assets[]` (`name`, `browser_download_url`, `size`).
- Сравнение версий по **SemVer** с текущей (`internal/version.Version`,
  подставляется через `-ldflags`). «Есть обновление» = `latest > current`.
- **HTTP-клиент с поддержкой прокси** (как `NewHTTPClient`): eopds может
  стоять за NAT/корпоративной сетью — адрес и токен прокси брать из настроек.
- **Кэш результата** (например, 10–30 мин), чтобы авто-проверка в UI не дёргала
  GitHub на каждую загрузку страницы и не упиралась в rate-limit.

## Артефакты релиза (GoReleaser)

Имя архивов по платформам (как nginx-ui `nginx-ui-<arch>.tar.gz`):
- Linux: `eopds-linux-amd64.tar.gz`, `eopds-linux-arm64.tar.gz`,
  `eopds-linux-armv7.tar.gz` (для NAS/роутеров);
- macOS: `eopds-darwin-amd64.tar.gz`, `eopds-darwin-arm64.tar.gz`;
- Windows: `eopds-windows-amd64.zip`.
- Рядом — **`checksums.txt`** (SHA-256/512) и (опционально) подписи.

> Docker-образы публикуются отдельно (GHCR/Docker Hub) с тегом = `tag_name`;
> Docker-ветка тянет именно образ, а не tar.gz.

## Binary-ветка (хост / systemd)

1. Проверить обновление (`latest > current`).
2. **Скачать** архив во временный каталог рядом с бинарником
   (`filepath.Dir(os.Executable())` — важно: та же ФС, чтобы rename был атомарным).
3. **Верифицировать**:
   - сверка **SHA-256** с `checksums.txt` (обязательно);
   - (если релизы подписаны — как minio/selfupdate: подпись архива).
4. Распаковать, взять бинарник `eopds` из архива.
5. Атомарная замена через `github.com/minio/selfupdate`:
   `PrepareAndCheckBinary` → `CommitBinary` (с откатом при ошибке).
6. Подождать ~1 с (дать записаться на диск), затем **лайв-перезапуск**:
   - если система `systemd` (`Restart=always`) — достаточно `os.Exit(0)`,
     супервизор поднимет новый бинарник;
   - если хотим без downtime — graceful restart (как `risefront.Restart()`
     в nginx-ui); для старта допустимо `os.Exit(0)` + `Restart=always`.
7. Старый бинарник сохранить как `eopds.old.<ts>` (для отката/отладки).
8. Защита от параллельных обновлений — `atomic.Bool`/`sync.Mutex`
   (`updateInProgress`).

## Docker-ветка (контейнер, OTA в 3 шага)

Основа — `internal/docker/ota.go`. Требует доступа к Docker-сокету
(`/var/run/docker.sock`), поэтому в режиме Docker:

1. **`GET /releases/latest`** → тег новой версии.
2. **`docker pull <image>:<tag>`** — с разбором JSON-стрима прогресса
   (агрегировать по слоям, отдавать % в UI/SSE).
3. **Шаг 1 (в текущем контейнере):** создать **временный контейнер** из нового
   образа с `entrypoint = ["eopds","upgrade-docker-step2"]`, пробросить те же
   `Binds` (volume: `/config`, `/books`) и ENV с именем старого контейнера
   (`EOPDS_CONTAINER_NAME`), запустить.
4. **Шаг 2 (во временном контейнере):** остановить старый, переименовать в
   `<name>_old`, **создать новый контейнер** из нового образа с **тем же
   конфигом** (env, ports, binds, restart policy, network) и запустить.
   Ошибки — с **откатом** к старому контейнеру.
5. **Шаг 3 (в новом контейнере при старте):** удалить старый (`_old`) и все
   временные контейнеры (`eopds-temp-*`).

> **Важный нюанс для eopds:** для OTA контейнеру нужен доступ к Docker API
> (сокет). Это повышение прав — документировать явно; в docker-compose
> монтировать `/var/run/docker.sock` **опционально** (флаг «разрешить
> самообновление»). Без сокета — режим «только уведомление о новой версии»
> (см. ниже).
>
> Альтернатива без сокета (проще и безопаснее): **проверять только версию**,
> а реальное обновление — на хосте (`docker compose pull && up -d`). Это режим
> по умолчанию, OTA — opt-in.

## API (stdlib-роутер, наш стиль)

| Метод | Путь | Назначение |
|---|---|---|
| `GET` | `/api/upgrade/check` | Проверить обновление: `current`, `latest`, `has_update`, `release_notes`, `channel`, `in_docker`. Кэшируется. |
| `GET` | `/api/upgrade/status` | Статус текущего/последнего обновления (защита от параллельного запуска). |
| `POST` | `/api/upgrade/run` | Запустить обновление (admin/root, CSRF). Docker → OTA; binary → подмена бинарника. |
| `GET` | `/api/upgrade/stream` | **SSE**-прогресс: этапы `checking` → `downloading` (%) → `verifying` → `replacing` → `restarting` → `done` / `error`. |

> `POST` отвечает `202 Accepted` + `Location: /api/upgrade/stream`.
> Права — только admin/root; CSRF для веб-формы. Для Docker-OTA — требовать
> включённого «разрешить самообновление» (сокет).
>
> Наш **существующий** роутер — stdlib `http.ServeMux` с Go 1.22-паттернами
> (`"GET /api/..."`). Стриминг — `Content-Type: text/event-stream`,
> `proxy_buffering off` на nginx (уже рекомендовано в Issue #5-чеклисте).

## UI (в стиле nginx-ui)

- **Автопроверка** при загрузке страниц / по таймеру (кэш): если `has_update`
  — **индикатор в правом верхнем углу** (значок/точка у версии), как у nginx-ui.
- **Настройки → Обновление**: текущая версия, кнопка «Проверить обновления»,
  результат (`latest`, дата, release notes), кнопка «Обновить сейчас»
  (если разрешено) либо инструкция для Docker (`docker compose pull && up -d`).
- **Прогресс**: модальное окно/панель с этапами и процентом (из SSE). После
  `restarting` — поллинг `/api/health` каждые 1.5 с; при появлении новой
  версии — «Обновлено», перезагрузка страницы.
- **i18n**: строки обновления — в `translations.json` (ru/en).

## Связка с деплоем / конфигом

- **Data-dir** (`EOPDS_CONFIG_DIR=/config`) и книги (`/books`) — вне бинарника,
  чтобы обновление их не трогало (у нас уже так).
- Порт 8080, каталоги `/config` и `/books`, ENV `EOPDS_*` — **контракт
  сохраняется** (не ломать существующие установки).
- systemd-юнит: `Restart=always` (пример — в docs/deploy).
- docker-compose: `restart: unless-stopped`; сокет — опционально.
- **Разрешение сети**: updater обращается к `api.github.com` и `github.com`
  (скачивание ассетов). За прокси — настройки прокси.

## Признак «наличие обновления» и SemVer

- Текущая версия — `internal/version.Version` (из `VERSION` через ldflags).
- Сравнение строго по SemVer (`MAJOR.MINOR.PATCH`; prerelease — по правилам
  SemVer). Если текущая — `dev`/пустая — обновление не предлагаем.
- Каналы: `stable` (по умолчанию) и `prerelease` (opt-in, для тестов).

## Чек-лист реализации

- [ ] `internal/version`: модель релиза, `GetRelease(channel)`, HTTP-клиент с
      прокси, кэш, сравнение SemVer.
- [ ] `internal/upgrader`: `DownloadLatestRelease` (прогресс через канал),
      проверка `checksums.txt` (SHA-256), распаковка архива.
- [ ] Binary: подмена бинарника через `minio/selfupdate` + lock + `os.Exit(0)`.
- [ ] Docker: детект режима (`/proc/self/mountinfo`, `/.dockerenv`);
      OTA в 3 шага (`upgrade-docker-step2`/`step3` подкоманды), откаты.
- [ ] API: `/api/upgrade/{check,status,run,stream}` + права + CSRF + SSE.
- [ ] UI: индикатор в углу, страница «Обновление», прогресс, i18n.
- [ ] GoReleaser: архивы по платформам + `checksums.txt`; GH Actions по тегу.
- [ ] Dockerfile/образ: подкоманды upgrade-step2/step3; документировать сокет.
- [ ] Документация: docker.md/systemd, прокси, «opt-in OTA vs pull».

## Ссылки на эталон

- `0xJacky/nginx-ui` → `internal/upgrader/` (`upgrade.go`, `binary.go`,
  `docker.go`, `progress.go`, `signature.go`), `internal/docker/ota.go`,
  `internal/version/release.go`, `internal/version/info.go`.
- Библиотека подмены бинарника: `github.com/minio/selfupdate`.
