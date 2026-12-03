# Архитектура eopds

> Целевая архитектура проекта (версия 0.1.0). Проект — самостоятельная
> Go-реализация, вдохновлённая идеями OPDS-каталогов. Этот документ —
> единственный источник истины о раскладке кода, правилах и карте доменов.

## Обзор

eopds — система для домашней библиотеки: OPDS-каталог, веб-интерфейс, админка,
онлайн-читалка, конвертация FB2→EPUB, сканер коллекции, самообновление.
Написано на **Go** (stdlib, без CGO), единый модуль `github.com/iAHTOH/eopds`.

## Принципы

1. **Модуль в корне.** `module github.com/iAHTOH/eopds`. Никаких вложенных
   каталогов модуля.
2. **Доменный дизайн, а не «свалка».** Код сгруппирован по бизнес-доменам
   (каталог, пользователи, общение, обновление), а не по типу файлов.
3. **Слои внутри домена.** Модели, сервисы и HTTP-слой разделены. HTTP-слой
   не лезет в SQL, а сервис не знает про `http.ResponseWriter`.
4. **Платформа отдельно.** Конфиг, логи, i18n, миграции, версия — в
   `internal/platform/*`, без бизнес-логики.
5. **Одна точка сборки HTTP.** Роутер (`internal/web/router`) собирает маршруты
   доменов; каждый домен регистрирует свои маршруты через `Registrar`.
6. **Читаемо для человека и ИИ.** Полные имена пакетов, один пакет — одно
   назначение, файлы по сущности (`book.go`, `book_handlers.go`, `book_test.go`).
7. **Без циклов.** Зависимости только «вниз»: `web → service → domain → platform/store`.

## Раскладка

```
eopds/
├── cmd/
│   └── eopds/                     # единственная точка входа (scan/serve/version)
├── internal/
│   ├── platform/                  # инфраструктура, не бизнес-логика
│   │   ├── config/                # ENV + config.json
│   │   ├── logx/                  # slog-обёртки
│   │   ├── i18n/                  # переводы (go:embed translations.json)
│   │   ├── migrate/               # миграции pg+sqlite (go:embed .sql)
│   │   └── version/               # VERSION через ldflags
│   ├── store/                     # БД: интерфейс Store + postgres/sqlite
│   ├── domain/                    # бизнес-модели и правила (чистый Go)
│   │   ├── book/                  # книга, автор, серия, жанр, метаданные
│   │   ├── user/                  # пользователь, роль, сессия, приглашение
│   │   ├── shelf/                 # книжная полка
│   │   ├── review/                # оценки и отзывы
│   │   └── event/                 # событие журнала системы
│   ├── service/                   # сценарии (use-cases), оркестрация репозиториев
│   │   ├── catalog/               # поиск/выдача каталога, навигация
│   │   ├── reading/               # читалка: прогресс, рендер, EPUB-экспорт
│   │   ├── account/               # регистрация, вход, пароли, приглашения
│   │   ├── messaging/             # личные сообщения, очередь писем
│   │   ├── notification/          # SMTP, подписки на новинки
│   │   ├── discovery/             # OPDS-каталог (Atom/JSON)
│   │   ├── scanning/              # сканер коллекции (walk/scansvc)
│   │   ├── events/                # журнал системы, скачивания, аналитика
│   │   └── selfupdate/            # проверка/применение обновлений, OTA
│   ├── media/                     # форматы файлов (без БД/HTTP)
│   │   ├── fb2/                   # парсер FB2
│   │   ├── fb2render/             # FB2 → безопасный XHTML (читалка/EPUB)
│   │   ├── epub/                  # сборка EPUB2/3/kepub
│   │   ├── charset/               # кодировки (windows-1251, koi8-r …)
│   │   └── metadata/              # метаданные EPUB/MOBI/PDF
│   └── web/                       # HTTP-слой (тонкий)
│       ├── router/                # ServeMux, сборка маршрутов, middleware
│       ├── middleware/            # auth, CSRF, rate-limit, role-guard
│       ├── render/                # html/template + go:embed, хелперы i18n/csrf
│       ├── static/                # css/js/img (go:embed)
│       └── handlers/              # хендлеры по доменам: catalog/, account/,
│                                  #   messaging/, settings/, events/, update/,
│                                  #   reading/, discovery/, install/, dashboard/
├── docs/                          # актуальная документация (индекс docs/README.md)
├── deploy/                        # Dockerfile, compose, dev-env, systemd
├── LICENSE                        # GPL-3.0-or-later, © 2026 iAHTOH
├── NOTICE                         # одна строка: «Вдохновлено идеями OPDS-каталогов»
├── README.md / README_RUS.md      # краткие, с нуля
├── VERSION                        # 0.1.0
└── go.mod / go.sum
```

## Как домен регистрирует HTTP

Каждый домен-хендлер реализует минимальный интерфейс, чтобы `router` не
знал деталей:

```go
// web/router
type Registrar interface {
    Register(mux *http.ServeMux)
}
```

`router.New(deps)` получает зависимости (store, сервисы, рендер, конфиг,
middleware) и вызывает `Register` для каждого раздела. Так добавлять маршруты
можно без правки «божественного» `server.go`.

## Правила зависимостей

- `domain/*` не импортирует ничего, кроме stdlib.
- `service/*` импортирует `domain/*` и `store` (через интерфейсы).
- `web/*` импортирует `service/*`, `render`, `middleware`; **не** импортирует
  `store` напрямую (только через сервисы).
- `platform/*` не импортирует `domain/service/web`.
- `media/*` — чистые функции над файлами/байтами, без БД.

## Миграции и схема БД

- Один файл `0001_baseline.sql` (pg и sqlite), `schema_version = 1`.
- Боевая БД на NAS уже содержит все таблицы; после проверки соответствия —
  один `UPDATE app_meta SET schema_version = 1 WHERE id = 1`.
- Будущие изменения — новые `0002_*.sql` в обеих СУБД + `schema_version + 1`.

## Версионирование и релизы

- `VERSION` — единственный источник; `0.1.0` на старте.
- Рабочая ветка — `dev`; релизы — теги `v*` в `master`.
- Релизные артефакты: `eopds_<ver>_<os>_<arch>.tar.gz` + `checksums.txt`,
  образ в GHCR — для работы самообновления/OTA.

## Порядок переезда (пошагово, с компиляцией)

1. Каркас: `go.mod` (новый модуль), `VERSION`, `LICENSE`, `NOTICE`,
   `.gitignore`/`.dockerignore`.
2. `platform/*` (config, logx, i18n, migrate, version) → `go build`.
3. `store` (миграции схлопнуть) → `go build`.
4. `media/*` (fb2, fb2render, epub, charset, metadata) → `go build`.
5. `domain/*` + `service/*` (выделение моделей и сценариев из admin) → `go build`.
6. `web/*` (router, middleware, render, static, handlers) → `go build`.
7. `cmd/eopds` (сканер как подкоманда) → `go build`.
8. `go vet`, `go test ./...`, gofmt — зелёные.
9. Docs и README (EN/RU) — с нуля; индекс и `docs/go/*` актуализировать.
10. Новый git-репозиторий (нулевая история), push в пустой `iAHTOH/eopds`,
    тег `v0.1.0` в `master`.
