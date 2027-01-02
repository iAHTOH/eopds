# Проверка версии и состояния через CLI и HTTP

На сервере с установленным бинарником выполните `eopds version`. Список команд покажет `eopds help`. Для контейнера смотрите версию работающего сервиса через HTTP.

Пример для сервера, слушающего локальный порт 8080:

```sh
curl -fsS http://127.0.0.1:8080/api/version
curl -fsS http://127.0.0.1:8080/healthz
```

HTTP 200 означает, что ответил веб-сервер. Проверьте ещё поле `status`: `ok` — проверка базы прошла, `no-db` — база не подключена, `error` — проверка не удалась. При `no-db` на новой установке откройте [мастер](https://eopds.ru/topic/14). При `error` на работающей проверьте доступность БД и [журнал](https://eopds.ru/topic/19).

Для обращения достаточно версии, статуса и типа БД. [Команды](https://github.com/iAHTOH/eopds/blob/master/docs/admin/cli.md) · [HTTP-маршруты](https://github.com/iAHTOH/eopds/blob/master/docs/admin/api.md)
