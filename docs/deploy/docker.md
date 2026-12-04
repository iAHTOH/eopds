# Запуск в Docker

## Требования

- Docker 24+
- Docker Compose v2+
- (опционально) внешний PostgreSQL 14+ для производственного использования
- каталог с книгами

## Вариант 1: PostgreSQL (рекомендуется)

> Пароль БД **не имеет дефолта** и не должен храниться в git. Задайте его
> через переменную окружения / `.env` (`EOPDS_DB_PASSWORD`) и используйте
> то же значение при создании роли в PostgreSQL. Сгенерировать надёжный
> пароль: `openssl rand -base64 24`.

```yaml
services:
  eopds:
    image: ghcr.io/iahtoh/eopds:latest
    container_name: eopds
    restart: unless-stopped
    ports:
      - "8080:8080"
    environment:
      TZ: Europe/Moscow
      EOPDS_DB_TYPE: postgres
      EOPDS_DB_HOST: 10.16.88.10
      EOPDS_DB_PORT: 5432
      EOPDS_DB_NAME: eopds
      EOPDS_DB_USER: eopds
      EOPDS_DB_PASSWORD: ${EOPDS_DB_PASSWORD:?set in .env}
    volumes:
      - ./config:/config
      - /srv/books:/books:ro
```

Подготовка БД (пароль подставьте свой — тот же, что в `.env`):

```sql
CREATE USER eopds WITH PASSWORD 'ЗАМЕНИТЕ_НА_СИЛЬНЫЙ_ПАРОЛЬ';
CREATE DATABASE eopds OWNER eopds;
GRANT ALL PRIVILEGES ON DATABASE eopds TO eopds;
```

## Вариант 2: SQLite (просто)

Файловая БД, ничего дополнительно поднимать не нужно.

```yaml
services:
  eopds:
    image: ghcr.io/iahtoh/eopds:latest
    container_name: eopds
    restart: unless-stopped
    ports:
      - "8080:8080"
    environment:
      TZ: Europe/Moscow
      EOPDS_DB_TYPE: sqlite
    volumes:
      - ./config:/config
      - /srv/books:/books:ro
```

## Запуск

```bash
docker compose pull
docker compose up -d
docker compose ps
docker compose logs -f
```

Веб-интерфейс: `http://SERVER_IP:8080`

## Обновление

```bash
docker compose pull
docker compose up -d
```

## Остановка

```bash
docker compose down
```

## Обратный прокси

Для публикации в интернет используйте Nginx / Caddy / Traefik.
Пример адреса: `https://books.example.com`.

См. также [configuration.md](configuration.md).

## Самообновление в контейнере

В контейнере бинарник подменить нельзя: раздел «Настройки → Обновления»
показывает команду для хоста:

```bash
docker compose pull && docker compose up -d
```

Сервис при этом сообщает о доступной версии (журнал «Сообщения системы»,
событие `update.available`). Период проверки — `EOPDS_UPDATE_CHECK_INTERVAL`
(по умолчанию `6h`, `0` — выключить). Подробнее —
[../go/self-update.md](../go/self-update.md).

## Сборка образа

Зависимость `github.com/iAHTOH/go-selfupdater` подключается по
опубликованному тегу (см. `go.mod`), поэтому `replace` на локальный
путь не нужен — образ собирается из исходников:

```bash
docker compose build eopds
docker compose up -d eopds
```

Для локальной разработки без тега можно временно вернуть `replace`:

```bash
cd eopds && go mod edit -replace github.com/iAHTOH/go-selfupdater=../../go-selfupdater
# ... разработка ...
git checkout go.mod go.sum   # вернуть зависимость по тегу
```

Сборка требует доступа к прокси модулей Go (`proxy.golang.org` / GitHub).
