# Установка в Docker и первый запуск

Для первой домашней библиотеки проще всего запустить **EOPDS с SQLite**:
нужен один контейнер, а база хранится рядом с настройками. Если хотите
обслуживать базу отдельно, выберите **PostgreSQL**. Выполните только один
вариант запуска, затем пройдите мастер и добавьте книги.

Если EOPDS уже запущен командой `eopds serve`, переходите сразу
к [мастеру установки](install.md#мастер-установки).

## Подготовка каталогов

Примеры рассчитаны на Linux `amd64` или `arm64` с Docker и плагином
Compose. Команды выполняйте на сервере в одном терминале. Проверьте
доступ к Docker и создайте отдельную папку для новой установки:

```bash
docker version
docker compose version
mkdir -p "$HOME/eopds/config" "$HOME/eopds/books"
cd "$HOME/eopds"
sudo chown 1000:1000 ./config
sudo chmod 700 ./config
```

Процесс в официальном образе работает с UID `1000`. Если на NAS права
управляются через ACL, дайте этому пользователю запись в `config`,
чтение книг и право прохода по их каталогам. Менять владельца книг не нужно.

| На сервере | В контейнере | Что здесь хранится |
| --- | --- | --- |
| `./config` | `/config` | Настройки, кэш и файл SQLite. Нужна запись. |
| `./books` | `/books` | Книги и архивы. Достаточно чтения (`ro`). |

Положите для проверки пару файлов EPUB или FB2 в `./books`. Если коллекция
уже есть, укажите её путь слева от двоеточия вместо `./books`, например
`/srv/library:/books:ro`. Копировать коллекцию в контейнер не нужно.

## Вариант 1. SQLite в одном контейнере

Создайте файл `compose.yaml` в `$HOME/eopds` со следующим содержимым:

```yaml
services:
  eopds:
    image: ghcr.io/iahtoh/eopds:latest
    restart: unless-stopped
    ports:
      - "127.0.0.1:8080:8080"
    volumes:
      - ./config:/config
      - ./books:/books:ro
```

Проверьте файл, загрузите образ и запустите библиотеку:

```bash
docker compose config -q
docker compose pull
docker compose up -d
docker compose ps
```

В мастере выберите **SQLite** и укажите `/config/eopds.db`. На сервере
появится файл `./config/eopds.db`. Сохраняйте весь каталог `config`,
а не только файл базы. Для запуска без Compose есть
[пример с docker run](../deploy/docker.md#sqlite-без-службы-postgresql).

## Вариант 2. EOPDS и PostgreSQL в Docker Compose

Для новой установки создайте в `$HOME/eopds` файл `compose.yaml` из
примера ниже. База запускается в сервисе `db`, её порт доступен только
внутри сети проекта. Том `pgdata` создаётся автоматически.

```yaml
services:
  db:
    image: postgres:16-alpine
    restart: unless-stopped
    environment:
      POSTGRES_DB: eopds
      POSTGRES_USER: eopds
      POSTGRES_PASSWORD: "${EOPDS_DB_PASSWORD:?Задайте EOPDS_DB_PASSWORD}"
    volumes:
      - pgdata:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U eopds -d eopds"]
      interval: 5s
      timeout: 5s
      retries: 10
  eopds:
    image: ghcr.io/iahtoh/eopds:latest
    restart: unless-stopped
    depends_on:
      db:
        condition: service_healthy
    environment:
      EOPDS_DB_TYPE: postgres
      EOPDS_DB_HOST: db
      EOPDS_DB_NAME: eopds
      EOPDS_DB_USER: eopds
      EOPDS_DB_PASSWORD: "${EOPDS_DB_PASSWORD:?Задайте EOPDS_DB_PASSWORD}"
      EOPDS_DB_SSLMODE: disable
    ports:
      - "127.0.0.1:8080:8080"
    volumes:
      - ./config:/config
      - ./books:/books:ro
volumes:
  pgdata:
```

Рядом с `compose.yaml` создайте файл `.env`. В текстовом редакторе
добавьте строку `EOPDS_DB_PASSWORD=` и сразу после знака `=` впишите
длинный случайный пароль из букв и цифр. Сохраните его в менеджере
паролей: он понадобится в мастере. Ограничьте доступ к файлу и запустите
оба сервиса:

```bash
chmod 600 .env
docker compose config -q
docker compose pull
docker compose up -d
docker compose ps
```

Дождитесь состояния `healthy` у `db`. В этом примере PostgreSQL работает
без TLS в сети Compose на одном сервере. Поэтому у `eopds` явно указано
`EOPDS_DB_SSLMODE: disable`. Для внешней базы настройте TLS и используйте
её адрес вместо `db`. Если у вас уже есть файлы из репозитория, см.
[запуск со штатным docker-compose.yml](../deploy/docker.md#postgresql-с-compose).

## Как открыть библиотеку с компьютера или NAS

В обоих примерах порт доступен только на сервере. Если браузер запущен
там же, откройте `http://127.0.0.1:8080/install`. Для удалённого сервера
можно открыть SSH-туннель с компьютера, заменив имя пользователя и адрес:

```bash
ssh -N -L 8080:127.0.0.1:8080 user@192.168.1.50
```

Оставьте терминал открытым и перейдите на тот же адрес в браузере
компьютера. Пока мастер доступен, первый посетитель может создать
администратора. Завершите установку до открытия доступа другим людям.

Для доступа из домашней сети после установки замените строку публикации
порта, например на `"192.168.1.50:8088:8080"`, где `192.168.1.50` — адрес
вашего NAS. Выполните `docker compose up -d eopds`. Теперь библиотека
откроется на `http://192.168.1.50:8088/`. Меняется порт на сервере,
внутри контейнера остаётся `8080`. Для доступа через интернет настройте
[HTTPS-прокси](../deploy/proxy.md).

## Мастер установки

1. Откройте `/install`. Для SQLite укажите `/config/eopds.db`. Для
   PostgreSQL из второго примера заполните поля по таблице ниже.
2. Создайте главного администратора: логин от трёх символов, отдельный
   пароль от восьми символов и его подтверждение. Email необязателен.
3. Подтвердите установку. EOPDS подготовит таблицы, создаст администратора
   и сохранит параметры в `/config/config.json`. Войдите с новым аккаунтом.

| Поле PostgreSQL | Что вводить |
| --- | --- |
| Хост | `db` — имя сервиса, не `localhost` |
| Порт | `5432` |
| Имя базы | `eopds` |
| Пользователь БД | `eopds` |
| Пароль БД | Значение `EOPDS_DB_PASSWORD` из `.env`, без имени переменной |

Внутри контейнера `localhost` означает сам EOPDS. Для уже работающего
PostgreSQL укажите доступное из контейнера имя сервера, порт, существующую
базу и пользователя с правом создавать таблицы в ней.

## Первое сканирование и проверка

1. Откройте «Настройки → Сканирование». Укажите `/books` или подкаталог,
   например `/books/fiction`, если на сервере книги лежат в `./books/fiction`.
2. Сохраните путь и нажмите «Запустить сканирование». Дождитесь окончания,
   найдите книгу по названию и откройте её в браузере.
3. Проверьте состояние приложения на сервере до смены адреса публикации:

```bash
curl -fsS http://127.0.0.1:8080/healthz
docker compose exec eopds sh -c 'test -s /config/config.json && echo "config.json OK"'
```

В JSON ожидаются `"status":"ok"` и `"db":"sqlite"` или `"db":"postgres"`.
HTTP 200 и состояние `healthy` у EOPDS сами по себе подтверждают только
доступность HTTP-сервера. Если видите `no-db`, база ещё не подключена.

В [«Настройки → Общие»](i18n-themes.md#базовый-url) сохраните адрес
библиотеки, доступный читателям. Проверьте его со второго устройства.
Для других читателей создайте [отдельные аккаунты](users.md). Библиотеку
можно подключить к [OPDS-приложению](../guide/opds.md),
[Telegram](../guide/telegram.md) или [WhatsApp](../guide/whatsapp.md).

## Если что-то пошло не так

Выполните из каталога с `compose.yaml`:

```bash
docker compose ps
docker compose logs --tail 80 eopds
docker compose exec eopds id
docker compose exec eopds ls -ld /config /books
docker compose exec eopds ls -la /books
```

- **Порт занят.** Замените `127.0.0.1:8080:8080` на `127.0.0.1:8088:8080`,
  повторите `docker compose up -d` и используйте порт `8088` в браузере.
- **Ошибка записи или после перезапуска снова открыт мастер.** Проверьте,
  что подключён прежний `./config`, UID `1000` может писать в него и база
  доступна. Не создавайте новую базу поверх существующей установки.
- **Книги не найдены.** Сравните вывод `ls` с содержимым папки на сервере.
  Если каталог пуст, проверьте левую часть `./books:/books:ro`; если файлы
  видны, проверьте путь сканирования и права чтения.
- **Не удаётся подключиться к PostgreSQL.** Проверьте журнал базы:
  `docker compose logs --tail 80 db`. При `server refused TLS connection` проверьте настройки
  TLS сервиса `eopds`. При ошибке пароля учтите, что изменение `.env`
  не меняет пароль пользователя в уже созданном томе `pgdata`.

Перед обновлением сделайте [резервную копию](backup.md). Храните `.env`
и `config.json` отдельно от общедоступных файлов. Подробнее:
[конфигурация](../deploy/configuration.md) · [сканирование](scanner.md) ·
[обновление контейнера](../deploy/docker.md#доступ-и-обновление).
