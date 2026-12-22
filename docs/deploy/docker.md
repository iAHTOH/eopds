# Развёртывание в Docker

Официальные образы `ghcr.io/iahtoh/eopds` доступны для Linux на `amd64`
и `arm64`. Для установки и обновления данных нужен постоянный каталог
`/config`. Книги обычно монтируют в `/books` только для чтения.

## PostgreSQL с Compose

Используйте [корневой Compose-файл](../../docker-compose.yml). Он запускает
EOPDS и PostgreSQL. Скопируйте [`.env.example`](../../.env.example) в `.env`,
замените шаблонный пароль и задайте `EOPDS_BOOKS_DIR`, если книги лежат
вне `./books`. Для `./config` нужны права записи пользователя контейнера
с UID `1000`.

```bash
docker compose up -d
docker compose logs -f eopds
```

В мастере на `http://localhost:8080/install` укажите хост PostgreSQL `db`,
порт `5432` и данные из `.env`. Compose использует `.env` для настройки
PostgreSQL. Подключение самого EOPDS сохраняется при установке.

Данные PostgreSQL находятся в томе `pgdata`, конфиг и кэши EOPDS — в
`./config`. Команда `docker compose stop` останавливает сервисы.
`docker compose down -v` удаляет том БД, поэтому её используют только
для намеренного удаления данных.

## SQLite без службы PostgreSQL

Создайте каталоги `config` и `books`, дайте UID `1000` право записи в
`config` и запустите контейнер.

```bash
docker run -d --name eopds -p 8080:8080 \
  -v "$PWD/config:/config" -v "$PWD/books:/books:ro" \
  ghcr.io/iahtoh/eopds:latest
```

В мастере выберите SQLite и путь `/config/eopds.db`. Файл базы и
конфигурация сохраняются на хосте. [Мастер установки](../admin/install.md)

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

Для обычного Compose-стека обновление выглядит так.

```bash
docker compose pull eopds
docker compose up -d eopds
```

Корневой Compose-файл обходится без Docker-сокета. Для кнопки обновления
в веб-интерфейсе нужны особые настройки, описанные в [Docker OTA](../admin/self-update.md).

## Сборка своего образа

```bash
docker build --build-arg COMMIT="$(git rev-parse --short HEAD)" -t eopds:local .
EOPDS_IMAGE=eopds:local docker compose up -d
```

Корневой Compose-файл использует `image:`. Если нужна сборка самим Compose,
включите закомментированный блок `build:` для сервиса `eopds`.
