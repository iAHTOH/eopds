# Конфигурация сервера

При старте EOPDS читает `config.json` в каталоге конфигурации. Если файла нет,
поддерживается старый `db.json`. Переменные окружения переопределяют параметры
файла. Переменные `EOPDS_DB_*` читаются при заданном `EOPDS_DB_TYPE`.
Изменённые в веб-интерфейсе параметры журнала сохраняются в БД и применяются
при следующем запуске поверх стартовой конфигурации.

| Переменная | Назначение |
| --- | --- |
| `EOPDS_SERVER_ADDR` | HTTP-адрес, по умолчанию `:8080` |
| `EOPDS_CONFIG_DIR` | Каталог конфигурации, по умолчанию `/config` |
| `EOPDS_ROOT_LIB` | Путь к книгам внутри контейнера, по умолчанию `/books` |
| `EOPDS_HOST_LIB` | Необязательный соответствующий абсолютный путь на хосте |
| `EOPDS_DB_TYPE` | `postgres` или `sqlite` |
| `EOPDS_DB_HOST`, `EOPDS_DB_PORT` | Хост и порт PostgreSQL, по умолчанию `localhost:5432` |
| `EOPDS_DB_NAME`, `EOPDS_DB_USER`, `EOPDS_DB_PASSWORD` | Имя БД, пользователь и пароль PostgreSQL |
| `EOPDS_DB_SSLMODE` | TLS для PostgreSQL. По умолчанию `disable` для localhost, loopback и Unix-сокета, `require` для остальных хостов, включая `db`. |
| `EOPDS_DB_PATH` | Путь к файлу SQLite |
| `EOPDS_BACKUP_DIR` | Каталог [резервных копий](../admin/backup.md) по умолчанию, обычно `/config/bak` |
| `EOPDS_LOG_LEVEL`, `EOPDS_LOG_HTTP` | [Журналирование](../admin/logging.md) |
| `EOPDS_UPDATE_*`, `EOPDS_GITHUB_TOKEN`, `DOCKER_HOST` | [Обновление и Docker OTA](../admin/self-update.md) |
| `EOPDS_TELEGRAM_BOT_TOKEN` | Необязательный токен [бота библиотеки](../guide/telegram.md). Имеет приоритет над токеном, сохранённым в «Настройки → Telegram». |

Для PostgreSQL без TLS в закрытой сети Compose передайте сервису `eopds`
одновременно `EOPDS_DB_TYPE=postgres` и `EOPDS_DB_SSLMODE=disable`.
Поля SSL в мастере нет. Для внешней базы `require` шифрует соединение,
а `verify-full` дополнительно проверяет сертификат и имя сервера при
настроенном доверии к центру сертификации.

`EOPDS_BOOKS_DIR` и `EOPDS_IMAGE` подставляет корневой Compose-файл. Это
переменные развёртывания, которые не требуется передавать в процесс EOPDS.

В форме сканирования указывайте путь, доступный процессу EOPDS. При
`EOPDS_HOST_LIB=/srv/library` и `EOPDS_ROOT_LIB=/books` путь
`/srv/library/fiction` преобразуется в `/books/fiction`. Другие пути
используются в том виде, в котором их ввели.

Мастер записывает в `config.json` параметры БД и данные root-администратора.
При сохранении каталогов сканирования обновляется `scan_paths`. Файл может
содержать пароль БД и хеш пароля администратора. Храните его как секрет
и сохраняйте вместе с резервной копией базы.
