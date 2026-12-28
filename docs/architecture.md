# Архитектура и сборка

EOPDS работает одним Go-процессом и использует PostgreSQL или SQLite.
Шаблоны, статика, переводы и SQL-миграции встроены в бинарник.

| Путь | Назначение |
| --- | --- |
| `cmd/eopds` | [Команды](admin/cli.md) `serve` (`admin`), `scan`, `backup`, `demo-seed`, `docs-epub`, `version`, `help` |
| `internal/web` | HTTP-маршруты, аутентификация, шаблоны, админка и обновления |
| `internal/store` | SQL, импорт, каталог и пользовательские данные |
| `internal/service/scanning` | обход файлов, разбор INPX и импорт в БД |
| `internal/service/discovery/opds` | представление каталога в OPDS 1.2 и 2.0 |
| `internal/service/backup`, `internal/service/contentkeys` | Резервные копии пользовательских данных и фоновое заполнение ключей книг |
| `internal/media` | Форматы книг, ключи содержимого, HTML читалки, экспорт EPUB, сборка руководства |
| `internal/help`, `docs` | руководство `/help`: markdown-главы из `docs/`, встроенные в бинарник |
| `internal/account/auth`, `internal/comms` | Пароли, почта, проверка адресов, Telegram и WhatsApp |
| `internal/platform`, `internal/events/emit` | конфигурация, миграции, переводы, версии, логирование и записи сканера |

Руководство пользователя (`/help`) собирается из тех же markdown-файлов, что
лежат в `docs/` на GitHub: `docs/README.md` задаёт группы и порядок глав, а
`internal/help` разбирает их при первом обращении. Отдельной копии текстов для
сайта нет. Из «Настроек» и профиля на нужные главы ведут ссылки «Подробнее
в руководстве»; точки входа размечены явными якорями `settings-...`.
После изменения Markdown пересоберите бинарник или контейнер. Для проверки
ссылок и сборки книги выполните `go test ./internal/help ./internal/media/docsgen`.
[Оглавление руководства](README.md)

Маршруты регистрируются в `internal/web/server.go`. Веб-скан передаёт записи
в `store.ImportBooks`. Подкоманда `eopds scan` запускает отдельный файловый
обход и печатает JSON Lines. [Порядок сканирования](admin/scanner.md)

Поток запроса: `браузер → internal/web (маршрут, сессия, шаблон) →
internal/store (SQL) → БД`; ответ собирается тем же путём обратно.
Отдельные обработчики обращаются к внешним службам: например, к SMTP,
мессенджерам, серверу синтеза речи и GitHub Releases.

### Фронтенд

Отдельной сборки фронтенда нет: шаблоны `html/template` лежат в
`internal/web/templates`, стили и небольшие скрипты — в `internal/web/static`
(обычный CSS и JavaScript без препроцессоров и сборщиков). Всё встраивается в
бинарник через `embed`, поэтому релиз — один исполняемый файл. Правки шаблонов
и статики не требуют `npm` и пересборки ассетов; статика отдаётся с gzip, ETag
и версией по содержимому. [Локализация и темы](admin/i18n-themes.md)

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
