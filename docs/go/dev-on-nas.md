# Разработка в контейнере на NAS

С этого момента основные правки кода ведутся **внутри контейнера `dev-env`
на NAS**, а не на рабочей машине. Так проще обоим: код, сканер, БД и Docker
живут рядом с настоящим стендом.

## Контейнер `dev-env`

```yaml
services:
  go-dev:
    image: mcr.microsoft.com/devcontainers/go:latest
    container_name: dev-env
    restart: unless-stopped
    command: sleep infinity          # держим контейнер живым
    network_mode: host               # прямой доступ к сети NAS (порты стенда)
    volumes:
      - /docker/dev-env/Project:/workspaces:cached   # проекты
      - /docker/dev-env/go-pkg-cache:/go/pkg         # кэш модулей/сборки
      - /var/run/docker.sock:/var/run/docker.sock    # Docker изнутри
    environment:
      - TZ=Europe/Moscow
```

Проверенные факты (на 2026-12-02):

| Что | Значение |
|---|---|
| Go | `go1.27.4 linux/amd64` |
| git | `2.56.1` |
| Пользователь | **root** (UID 0) |
| `/workspaces` | пуст (клонируем репозиторий сюда) |
| Доступ к GitHub | есть (`git ls-remote` работает) |
| **Docker CLI** | **отсутствует** (`docker: executable file not found`) |

## Известные ограничения и решения

### 1. Нет docker CLI в `dev-env`

Сокет проброшен, но бинарника `docker` в образе нет — собрать/запустить
контейнер стенда изнутри нельзя. Варианты:

- **A. Доустановить CLI в dev-env** (рекомендуется для полноценной работы):

  ```sh
  docker exec -it dev-env bash -c '
    apt-get update && apt-get install -y docker.io docker-compose-plugin'
  ```

  (или положить статический бинарник `docker` из `docker:cli` в `/usr/local/bin`).

- **B. Собирать образ на хосте NAS по SSH** (как сейчас):
  `ssh hnas 'cd /root/eopds && docker compose up -d --build eopds'`.

### 2. Права (root в контейнере, `ahtoh:1001` на хосте)

`/workspaces` принадлежит `root:users` с SGID, запись есть (проверено).
Но файлы, созданные в dev-env от root, будут `root:root` на хосте —
git/редактор на хосте может ругаться. Варианты:

- работать полностью внутри dev-env (git, тесты, сборка там же);
- либо добавить в `dev-env` пользователя с UID/GID хоста (`1001`) и
  пересоздать контейнер с `user: "1001:1001"`.

### 3. `network_mode: host`

Контейнер в сети хоста: к стенду — `http://127.0.0.1:8088` (eopds) и
`127.0.0.1:5432` (PostgreSQL) изнутри dev-env.

## Шаги переезда (однократно)

```sh
# 1. Клонировать репозиторий в /workspaces внутри dev-env
docker exec -it dev-env bash
git config --global user.name  "iAHTOH"
git config --global user.email "<ваш e-mail>"
git config --global --add safe.directory /workspaces/eopds
git clone https://github.com/iAHTOH/eopds.git /workspaces/eopds
cd /workspaces/eopds && git checkout dev

# 2. Сборка и тесты (Go)
cd eopds
go build ./... && go test -count=1 ./...

# 3. (опционально) доустановить docker CLI — см. «Ограничение 1»
```

## Alembic — ничего не нужно

Схему БД ведёт Go-мигратор (`internal/migrate`), Python/Django удалён.
Отдельные `alembic` не используются и не нужны.

## Сборка и запуск стенда

На хосте NAS (пока нет docker CLI в dev-env):

```sh
ssh hnas 'cd /root/eopds && docker compose up -d --build eopds'
```

Проверка:

```sh
curl -s http://127.0.0.1:8088/api/health        # status/schema_version/version
docker exec eopds /usr/local/bin/eopds version
```

## БД стенда на NAS

| Параметр | Значение |
|---|---|
| Хост/порт | `pg18` в сети compose (с хоста — `127.0.0.1:5432`) |
| Пользователь | `eopds_test` |
| Пароль | `Apollon13` |
| База | `eopds_test` |
| Пользователи UI | `admin`, `moderator`, `reader` — пароль `Qwe!@#123` |

```sh
docker exec -e PGPASSWORD=Apollon13 pg18 psql -U eopds_test -d eopds_test -c '\dt'
```

## Что ещё нужно доделать для OTA

Рабочий контейнер собран локально (`eopds`), поэтому Docker OTA из
UI возвращает `local_image`. Чтобы OTA заработала на NAS, нужен образ в
реестре (GHCR) и workflow публикации по тегу — отдельная задача.
