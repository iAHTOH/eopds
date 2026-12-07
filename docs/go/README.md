# Go-реализация eopds

Единый Go-модуль с подкомандами. Стек — чистый stdlib, CGO выключен.

## Структура

```
eopds/
├── go.mod
├── VERSION                 # источник версии (ldflags → platform/version)
├── cmd/
│   └── eopds/
│       ├── main.go          # подкоманды serve/admin/version
│       └── scan.go          # подкоманда scan (сканер коллекции)
├── internal/
│   ├── platform/            # инфраструктура
│   │   ├── config/          # ENV (EOPDS_*), config.json
│   │   ├── logx/            # slog
│   │   ├── i18n/            # translations.json (go:embed)
│   │   ├── migrate/         # миграции pg+sqlite (go:embed)
│   │   └── version/         # версия, commit, build-time
│   ├── store/               # интерфейс Store + postgres/sqlite
│   ├── media/               # форматы: fb2, fb2render, epub, charset, metadata
│   ├── account/auth/        # пароли (PBKDF2-SHA256), сессии
│   ├── comms/               # mail (SMTP), emailcheck (MX)
│   ├── events/emit/         # событийный эмиттер (JSON Lines)
│   ├── service/             # сценарии
│   │   ├── discovery/opds/  # OPDS 1.2 / 2.0
│   │   └── scanning/        # scansvc + walk (обход ФС)
│   └── web/                 # HTTP: сервер, хендлеры, templates, static
│       ├── server.go
│       ├── templates/
│       └── static/
```

## Подкоманды

### `eopds scan`

Параллельный сканер (нативный приёмник в БД — `internal/scansvc`).
Параметры: `--root`, `--workers`, `--zip`, `--exts`, `--level`.
Выдаёт JSON Lines в stdout (контракт `meta`). Подробнее — [scanner.md](scanner.md).

### `eopds admin` / `eopds serve`

HTTP-сервер админки и API. В разработке слушает отдельный порт
(`--addr`/`EOPDS_SERVER_ADDR`, по умолчанию `:8080`).
При первом запуске (пустая/ненастроенная БД) показывает **мастер установки**
(`/install`) — см. [install.md](install.md). Эндпоинты — в [api.md](api.md).

Веб-библиотека (страницы `/library/*`, каркас, указатель) — [library.md](library.md).
Дашборд и журнал событий («Сообщения системы») — [system-events.md](system-events.md).
Почта (SMTP), проверка адресов и сброс пароля по e-mail — [mail.md](mail.md).

### Журнал и отладка

Уровень журнала и построчный журнал HTTP-запросов настраиваются без правки
кода (`EOPDS_LOG_LEVEL`, `EOPDS_LOG_HTTP`, секция `log` в `config.json`).
Диагностические сообщения остаются в коде, но при обычных настройках не
пишутся и не форматируются. Тайминги сканера и методика поиска узкого
места — [logging.md](logging.md).

## Сборка

```bash
cd eopds
CGO_ENABLED=0 go build -trimpath \
  -ldflags "-s -w -X main.version=$(cat ../VERSION)" \
  -o eopds ./cmd/eopds
```

## Версия

Единый источник — `VERSION` в корне репозитория. См. [../versioning.md](../versioning.md).
