# Dev-среда `dev-env` (образ + OMV)

Готовые артефакты для разработки в контейнере на NAS. Собирается **в OMV**
(Services → Compose → Dockerfiles), поэтому переживает любой recreate, а
обновление — кнопкой Build.

## Файлы

| Файл | Назначение |
|---|---|
| [Dockerfile](Dockerfile) | Образ `eopds-dev`: база `devcontainers/go` + python3(pip/venv/yaml/regex), `gh`, jq/tree/ripgrep, credential helper для git |
| [compose.yml](compose.yml) | Сервис `dev-env`: `network_mode: host`, `user: 1000:100`, кэши на volume, `GH_TOKEN` из env, docker CLI с хоста |
| [env.example](env.example) | Шаблон переменной `GIT_TOKEN` (копировать в переменные стека OMV, не в git) |

## Идея

- **Образ — декларация окружения.** Всё, что не входит в `devcontainers/go`,
  ставится слоями в Dockerfile и **переживает recreate**.
- **Секреты — не в образе.** `GH_TOKEN` передаётся в рантайме из переменной
  стека OMV. Git аутентифицируется через `gh`: в Dockerfile прописан
  `credential.https://github.com.helper '!gh auth git-credential'`, и `git`
  берёт токен из `GH_TOKEN`.
- **Кэши и HOME — на bind.** `/go` (модули+build) и `/workspaces/.home`
  (VS Code-сервер, конфиг gh) переживают recreate.
- **Docker CLI — с хоста**, через bind (`/usr/bin/docker` + плагины): образ не
  раздувается, версия как на хосте. Сокет проброшен — сборка стенда изнутри.

## Порядок (через OMV)

1. **Services → Compose → Dockerfiles**: создать Dockerfile с содержимым
   [Dockerfile](Dockerfile), имя — `eopds-dev.Dockerfile`; нажать Build
   (получится `eopds-dev:latest`).
2. **Services → Compose → Files**: создать стек с содержимым
   [compose.yml](compose.yml).
3. **Переменные стека**: добавить `GIT_TOKEN=<токен>` (по [env.example](env.example)),
   либо файл `/docker/dev-env/dev-env.env` с правами `600`.
4. **Up**. Проверка:
   ```sh
   docker exec dev-env sh -c 'go version; git --version; python3 --version; pip3 --version; gh --version'
   docker exec dev-env git ls-remote https://github.com/iAHTOH/eopds.git HEAD   # хеш = git+токен работают
   ```
5. **VS Code**: Remote-SSH → `hnas` → Dev Containers: Attach to Running
   Container → `dev-env` → File → Open Folder → `/workspaces`.
   Плагин **Go** → «Install in Container». Далее — [../../go/dev-on-nas.md](../../go/dev-on-nas.md).

## Права

`user: "1000:100"` = `ahtoh:users` на хосте. Папки
`/docker/dev-env/Project` и `/docker/dev-env/go-pkg-cache` должны быть
**rw для 1000:100** (OMV Shared Folders). `HOME=/workspaces/.home` создаётся
на bind-томе — контейнер сам его запишет (создайте заранее при необходимости).

## Безопасность

- `GH_TOKEN` виден в `docker inspect`/`environ` — для dev-стенда приемлемо;
  для production так нельзя (используйте секреты/SSH-ключ без env).
- Токен — **fine-grained PAT** только на `iAHTOH/eopds`, `Contents: Read and write`.
- `env.example` — шаблон; реальный токен в git не попадает (`.gitignore`).
