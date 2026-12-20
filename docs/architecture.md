# Архитектура и сборка

EOPDS работает одним Go-процессом и использует PostgreSQL или SQLite.
Шаблоны, статика, переводы и SQL-миграции встроены в бинарник.

| Путь | Назначение |
| --- | --- |
| `cmd/eopds` | `serve` (синоним `admin`), `scan` и `version` |
| `internal/web` | HTTP-маршруты, аутентификация, шаблоны, админка и обновления |
| `internal/store` | SQL, импорт, каталог и пользовательские данные |
| `internal/service/scanning` | обход файлов, разбор INPX и импорт в БД |
| `internal/service/discovery/opds` | представление каталога в OPDS 1.2 и 2.0 |
| `internal/media` | FB2, кодировки, HTML читалки и EPUB |
| `internal/account/auth`, `internal/comms` | пароли, отправка писем, проверка адресов и клиент Telegram Bot API |
| `internal/platform`, `internal/events/emit` | конфигурация, миграции, переводы, версии, логирование и записи сканера |

Маршруты регистрируются в `internal/web/server.go`. Веб-скан передаёт записи
в `store.ImportBooks`. Подкоманда `eopds scan` запускает отдельный файловый
обход и печатает JSON Lines. [Порядок сканирования](go/scanner.md)

## Сборка из корня репозитория

Используйте версию Go из [`.go-version`](../.go-version).

```bash
CGO_ENABLED=0 go build -trimpath \
  -ldflags "-X github.com/iAHTOH/eopds/internal/platform/version.Version=$(cat VERSION)" \
  -o eopds ./cmd/eopds
./eopds version
go vet ./...
go test -count=1 ./...
```

Часть тестов поднимает локальные HTTP- и SMTP-серверы. Для обычной проверки
пакетов отдельная база PostgreSQL не нужна. Порядок публикации бинарников и
образов описан в [документе о релизах](versioning.md).
