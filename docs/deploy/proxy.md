# HTTPS-прокси перед EOPDS

EOPDS работает по обычному HTTP и рассчитан на то, что снаружи его закрывает
прокси с сертификатом. Ниже — рабочий пример для nginx: он проверен на
публичном демо проекта. Замените `library.example.com`, пути к сертификатам и
адрес приложения (`10.16.88.3:8099`).

```nginx
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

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

    # Загрузка аватаров, логотипа и резервных копий.
    client_max_body_size 50M;

    location / {
        proxy_pass http://10.16.88.3:8099;
        proxy_http_version 1.1;

        proxy_set_header Host              $host;
        proxy_set_header X-Forwarded-Host  $host;
        proxy_set_header X-Real-IP         $remote_addr;
        proxy_set_header X-Forwarded-For   $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;

        # Живые обновления в сообщениях и ходе сканирования.
        proxy_set_header Upgrade    $http_upgrade;
        proxy_set_header Connection $connection_upgrade;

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
- **Схема не важна**: за прокси приложение видит http, поэтому `https` из
  `Origin` не сверяется. Редирект с http на https делает сам прокси.
- **`client_max_body_size`** — иначе загрузка резервной копии и обложек
  упрётся в стандартный мегабайт nginx.
- **`proxy_buffering off` и большие таймауты** — книги отдаются потоком,
  а конвертация в читалку занимает время.
- **`Upgrade`/`Connection`** — для живых обновлений страниц.

Проверить, что приложение видит запросы как надо, можно по журналу: после
входа в браузере в нём не должно быть строк «запрос с чужого источника
отклонён». Если они есть, сверьте `Host`/`X-Forwarded-Host` в конфигурации
прокси.

[Защита веб-интерфейса](../security.md) · [Развёртывание в Docker](docker.md)
