# AGENTS.md — Инструкции для AI-агента (EOPDS)

## 1. Обзор проекта и окружение
* **Проект:** `https://github.com` (лицензия `GPL-3.0-or-later`).
* **Языки и стек:** Go `1.27` (`.go-version`), HTML-шаблоны, Vanilla JS, PostgreSQL 18 / SQLite.
* **Локальные инструменты:** `go`, `docker`, `goreleaser`, `gh`.
* **Структура кода:**
  * `cmd/eopds` — точка входа, подкоманды `serve` (`admin`), `scan`, `version`, `docs-epub`.
  * `internal/web` — HTTP-сервер, middleware безопасности (CSP, CSRF, Same-Origin), шаблоны, статика (`static/js/ui-guards.js`).
  * `internal/store` — слой работы с БД (PostgreSQL и SQLite).
  * `internal/platform/migrate/migrations/{pg,sqlite}` — миграции обеих СУБД (проверять синхронность при изменениях схемы).
  * `internal/media` — сканирование архивов, конвертация FB2/EPUB, генерация EPUB-документации (`docsgen`).
  * Остальные пакеты: `account`, `comms`, `events`, `platform`, `service`.
* **Документация:** `docs/README.md`, `docs/security.md`, `docs/roadmap.md`, `docs/deploy/hnas.md`, `docs/deploy/demo.md`, `docs/deploy/proxy.md`, `docs/go/self-update.md`.

## 2. Правила безопасности и запреты (Критические)
1. **Изоляция инфраструктуры (`hnas`):**
   * Работать разрешено **только** с Compose-проектом `eopds-test` (сервис/контейнер `eopds-go` в `/root/eopds/docker-compose.hnas.yml`).
   * **СТРОГО ЗАПРЕЩЕНО** трогать контейнер `eopds` (это рабочий форум NodeBB), запускать `docker system prune`, `docker compose down` без указания проекта или выполнять команды с флагом `--remove-orphans`.
   * **СТРОГО ЗАПРЕЩЕНО** подключаться к серверу `dnas` или вносить изменения в продакшен-стенд `demo.eopds.ru` (кроме чтения логов/эндпоинтов `/healthz`).
2. **Политика безопасности веб-слоя (CSP):**
   * Запрещено добавлять инлайновые обработчики событий (`onclick`, `onsubmit`, `onchange`, `onerror`) в HTML-шаблоны — использовать `data-confirm`, `data-autosubmit`, `data-fallback-src` из `static/js/ui-guards.js`.
   * Любые `<script>` в шаблонах обязаны иметь `nonce="{{.CSPNonce}}"`.
   * Учитывать специфику читалки при работе со стилями: blob-документы наследуют CSP родительского окна.
3. **Работа с Git и секретами:**
   * Перед релизными действиями проверять расхождение веток `dev` и `master`.
   * Не записывать реальные пароли, токены и содержимое `/docker/eopds_test/config.json` в коммиты и документацию.

## 3. Команды проверки и сборки
Перед завершением любой задачи или этапа аудита обязательно выполнять локальные проверки:
```bash
gofmt -l cmd internal
go build ./...
go vet ./...
go test -count=1 ./...
```
*Примечание: для части веб- и SMTP-тестов требуется возможность открывать локальный TCP-порт. Тесты SQLite работают автономно без поднятого PostgreSQL.*

## 4. Доступ к тестовому стенду `hnas`
* **SSH-подключение:** алиас `hnas` (`root@10.16.88.3:10022`). Если системный конфиг блокирует доступ из песочницы агента, использовать `ssh -F "$HOME/.ssh/config" hnas`.
* **Контейнер приложения:** `eopds-go` (порт `8088 -> 8080`, URL: `https://iahtoh.ru`).
* **Пути внутри контейнера:** `/config` (`/docker/eopds_test`), `/books` (только чтение), `/var/run/docker.sock` (для проверки Docker OTA).
* **База данных:** PostgreSQL 18.7 (контейнер `pg18`, порт `5433`), база и пользователь `eopds_test`.
  * **Важно (TLS/sslmode):** начиная с версии `0.1.94` для PostgreSQL на не-loopback хосте `sslmode` по умолчанию выбирается `require`. На стенде `hnas` PostgreSQL работает с `ssl=off`, поэтому без явного `sslmode=disable` в `/docker/eopds_test/config.json` (или `EOPDS_DB_SSLMODE=disable` в окружении контейнера) приложение не подключается к БД (`server refused TLS connection`) и открывает мастер установки `/install`. При изменении стенда/конфигурации проверять это после обновления.
* **Тестовые учётные данные стенда:**
  * PostgreSQL (`eopds_test`): `Apollon13`
  * Веб-интерфейс и OPDS (`admin`, `moderator`, `reader`): `Qwe!@#123`

### Диагностика стенда
```bash
ssh hnas 'docker ps --filter name=^/eopds-go\$'
ssh hnas 'docker logs --tail 50 eopds-go'
ssh hnas 'docker exec eopds-go /usr/local/bin/eopds version'
ssh hnas 'docker exec pg18 psql -U eopds_test -d eopds_test -tAc "SELECT 1"'
curl -fsS --max-time 10 https://iahtoh.ru
```

## 5. Правила проведения аудита проекта
При проверке кодовой базы уделять особое внимание следующим зонам:
1. **Безопасность:** защита от Path Traversal при распаковке ZIP/FB2 и раздаче файлов, проверка `sameOriginGuard` и CSRF, утечки файловых дескрипторов при массовом сканировании архивов.
2. **Конкурентность и БД:** состояние гонки (`go test -race ./...`), блокировки SQLite (`SQLITE_BUSY`) при параллельной записи, идентичность схем и индексов в миграциях `pg` и `sqlite`.
3. **Docker OTA:** корректность освобождения мьютексов при ошибках обновления, обработка `.ota-status` и отдача статики после перезапуска контейнера.
4. **Формат отчёта:** группировать найденные проблемы по критичности (Critical / High / Medium / Low) с указанием точного файла, строки, сути уязвимости/бага и готового способа исправления.
