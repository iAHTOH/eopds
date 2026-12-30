# Развёртывание в Docker

Официальные образы `ghcr.io/iahtoh/eopds` доступны для Linux на `amd64`
и `arm64`. Для установки и обновления данных нужен постоянный каталог
`/config`. Книги обычно монтируют в `/books` только для чтения.

Для установки без клонирования репозитория откройте
[пошаговую инструкцию с двумя готовыми файлами Compose](../admin/install.md).

## PostgreSQL с Compose

Используйте [корневой Compose-файл](../../docker-compose.yml). Он запускает
EOPDS и PostgreSQL. Скопируйте [`.env.example`](../../.env.example) в `.env`,
замените шаблонный пароль и задайте `EOPDS_BOOKS_DIR`, если книги лежат
вне `./books`. Для `./config` нужны права записи пользователя контейнера
с UID `1000`. В новой копии репозитория выполните:

```bash
mkdir -p config books
sudo chown 1000:1000 config
sudo chmod 700 config
cp -n .env.example .env
chmod 600 .env
```

Отредактируйте `.env` перед запуском. В штатном стеке сервис `db`
работает без TLS, а EOPDS по умолчанию требует TLS для адреса `db`.
Создайте рядом с `docker-compose.yml` файл `docker-compose.override.yml`
для подключения по внутренней сети проекта:

```yaml
services:
  eopds:
    environment:
      EOPDS_DB_TYPE: postgres
      EOPDS_DB_HOST: db
      EOPDS_DB_NAME: "${EOPDS_DB_NAME:-eopds}"
      EOPDS_DB_USER: "${EOPDS_DB_USER:-eopds}"
      EOPDS_DB_PASSWORD: "${EOPDS_DB_PASSWORD:?Задайте EOPDS_DB_PASSWORD}"
      EOPDS_DB_SSLMODE: disable
```

Запускайте Compose из корня проекта без `-f`, чтобы он автоматически
подхватил оба файла. Для установки только с самого сервера измените
публикацию порта в основном файле на `"127.0.0.1:8080:8080"`.

```bash
docker compose config -q
docker compose up -d
docker compose ps
docker compose logs --tail 50 eopds
```

В мастере на `http://localhost:8080/install` поля PostgreSQL уже заполнены
из `docker-compose.override.yml`: хост `db`, порт `5432`, имя базы и
пользователь из `.env`. Введите пароль базы из `.env` и создайте
администратора. Параметры окружения из дополнительного файла имеют
приоритет над `config.json` при последующих запусках.

Данные PostgreSQL находятся в томе `pgdata`, конфиг и кэши EOPDS — в
`./config`. Команда `docker compose stop` останавливает сервисы.
`docker compose down -v` удаляет том БД, поэтому её используют только
для намеренного удаления данных.

## SQLite без службы PostgreSQL

Создайте каталоги `config` и `books`, дайте UID `1000` право записи в
`config` и запустите контейнер.

```bash
mkdir -p config books
sudo chown 1000:1000 config
sudo chmod 700 config
docker run -d --name eopds --restart unless-stopped \
  -p 127.0.0.1:8080:8080 \
  -v "$PWD/config:/config" -v "$PWD/books:/books:ro" \
  ghcr.io/iahtoh/eopds:latest
```

Откройте `http://127.0.0.1:8080/install` на сервере. В мастере
выберите SQLite и путь `/config/eopds.db`. Файл базы и
конфигурация сохраняются на хосте. Для просмотра журнала используйте
`docker logs --tail 50 eopds`, для остановки и запуска — `docker stop eopds`
и `docker start eopds`. [Первое сканирование и проверка](../admin/install.md#первое-сканирование-и-проверка)

## Бот Telegram

Введите токен в меню «Настройки → Telegram». Если вы управляете токеном
через конфигурацию развёртывания, задайте `EOPDS_TELEGRAM_BOT_TOKEN` в `.env`
и выполните `docker compose up -d eopds`. При запуске через `docker run`
передайте переменную с помощью `--env EOPDS_TELEGRAM_BOT_TOKEN`.
[Настройка и проверка бота](../guide/telegram.md)

## Серверный синтез речи (Silero)

Озвучка книг серверным голосом необязательна и вынесена в отдельный сервис
`silero` под профилем `speech`: сам EOPDS остаётся лёгким. Сервис не
запускается обычным `docker compose up -d`, его включают отдельно:

```bash
docker compose --profile speech up -d silero
```

Модель хранится в томе `silero_models` и скачивается при первом запуске
(нужен доступ к models.silero.ai). Адрес для настроек — `http://silero:9898`,
если контейнеры в одной сети Compose. Проверка ресурсов и синтеза —
в меню «Настройки → Озвучка».
[Серверный голос Silero](../guide/speech.md#серверный-голос-silero)

## Доступ и обновление

Для внешнего доступа используйте HTTPS через обратный прокси.
Пересылайте `Host`, `X-Forwarded-Proto` и `X-Forwarded-For`.
Если прокси работает на том же хосте, опубликуйте порт EOPDS только на
локальном интерфейсе, например `127.0.0.1:8080:8080`.

Перед обновлением [сделайте резервную копию](../admin/backup.md) и
дождитесь завершения сканирования, очистки и операций с копиями.

### Вручную через Compose

Для обычного Compose-стека достаточно скачать новый образ и пересоздать
только EOPDS; база и остальные сервисы проекта не перезапускаются:

```bash
docker compose pull eopds
docker compose up -d --no-deps eopds
docker compose ps
curl -fsS http://127.0.0.1:8080/healthz
```

Имя сервиса `eopds` замените, если в вашем `compose.yaml` оно другое.
Docker-сокет в контейнер при этом пробрасывать не нужно. Контейнер,
запущенный без Compose (`docker run`), обновляют вручную: скачивают
`ghcr.io/iahtoh/eopds:latest` и пересоздают контейнер с прежними томами
`/config` и `/books`.

### Одной кнопкой в интерфейсе

Для обновления из «Настройки → Обновления» сервис EOPDS должен быть создан
Docker Compose (одна реплика), использовать образ из реестра с тегом
`latest`, иметь bind-монтирование `/config` и доступ к
`/var/run/docker.sock` через `group_add` с GID группы сокета хоста.
Полный пример `compose.yaml` с пояснением каждого параметра, требования
к файлам Compose и окружения и описание этапов обновления находятся в
[Docker OTA](../admin/self-update.md#docker-ota) и
[инструкции по установке](../admin/install.md#вариант-1-sqlite-в-одном-контейнере).

Корневой Compose-файл обходится без Docker-сокета. Для кнопки обновления
раскомментируйте в нём `group_add` и строку `/var/run/docker.sock`, указав
фактический GID сокета. В OpenMediaVault EOPDS использует все файлы Compose
и окружения исходного проекта, включая общий `global.env`; EOPDS не
перезаписывает эти файлы. Доступ к Docker-сокету равносилен широким правам
на хосте — если он недопустим, обновляйте контейнер вручную.

## Сборка своего образа

```bash
docker build --build-arg COMMIT="$(git rev-parse --short HEAD)" -t eopds:local .
EOPDS_IMAGE=eopds:local docker compose up -d
```

Корневой Compose-файл использует `image:`. Если нужна сборка самим Compose,
включите закомментированный блок `build:` для сервиса `eopds`.
