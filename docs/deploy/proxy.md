# HTTPS-прокси перед EOPDS

EOPDS работает по обычному HTTP и рассчитан на то, что снаружи его закрывает
прокси с сертификатом. В примере nginx работает на том же сервере, где
Docker публикует EOPDS на `127.0.0.1:8080`. Замените `library.example.com`
и пути к сертификатам. Для nginx в той же сети Compose укажите в `proxy_pass`
адрес `http://eopds:8080`: внутри контейнера `127.0.0.1` ведёт к самому nginx.

```nginx
server {
    listen 80;
    listen [::]:80;
    server_name library.example.com;
    return 301 https://$host$request_uri;
}

server {
    listen 443 ssl;
    listen [::]:443 ssl;
    http2 on;
    server_name library.example.com;

    ssl_certificate     /etc/nginx/ssl/library.example.com/fullchain.cer;
    ssl_certificate_key /etc/nginx/ssl/library.example.com/private.key;

    # Загрузка аватаров, логотипа и главного изображения.
    client_max_body_size 50M;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;

        proxy_set_header Host              $host;
        proxy_set_header X-Forwarded-Host  $host;
        proxy_set_header X-Real-IP         $remote_addr;
        proxy_set_header X-Forwarded-For   $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;

        # Крупные книги и потоковая отдача без лишней буферизации.
        proxy_buffering off;
        proxy_connect_timeout 60s;
        proxy_read_timeout 600s;
        proxy_send_timeout 600s;
    }
}
```

Что важно в этом примере:

- **`Host $host`** — приложение сравнивает адрес из `Origin` и `Referer` с
  хостом запроса. Если прокси переписывает `Host` на внутренний адрес,
  добавьте `X-Forwarded-Host $host`: по нему проверка тоже проходит.
- **`X-Forwarded-Proto`** передаёт внешнюю схему. Для HTTPS это важно при
  установке защищённых cookie. Редирект с HTTP на HTTPS делает сам прокси.
- **`client_max_body_size`** — лимит запроса должен вмещать изображение
  и служебные поля формы. Само приложение ограничивает размер
  [изображений оформления](../admin/i18n-themes.md#оформление-главной-страницы).
- **`proxy_buffering off` и большие таймауты** — книги отдаются потоком,
  а конвертация в читалку занимает время.

Укажите `https://library.example.com` в «Настройки → Общие → Базовый URL».
Проверьте ссылку OPDS в профиле. Адрес прокси не подставляется в неё
автоматически.

Проверить, что приложение видит запросы как надо, можно по журналу: после
входа в браузере в нём не должно быть строк «запрос с чужого источника
отклонён». Если они есть, сверьте `Host`/`X-Forwarded-Host` в конфигурации
прокси.

[Защита веб-интерфейса](../security.md) · [Развёртывание в Docker](docker.md)
