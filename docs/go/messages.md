# Личные сообщения и подписки на уведомления

Внутренняя переписка пользователей портала и e-mail-уведомления о ней.
Появилось в версии 0.67.3 (schema_version 11, миграция
`0011_dm_subscriptions.sql`).

Подсистема отвечает за:

- **диалоги 1-на-1** между пользователями (`/messages`);
- **уведомление о новых сообщениях по e-mail** — одно письмо на диалог,
  с задержкой (не на каждое сообщение);
- **подписку на новинки** (`user_subscriptions`, kind=`new_books`) — сводка
  о новых поступлениях в библиотеке.

## Модель данных

| Таблица | Назначение |
|---------|------------|
| `dm_conversations` | диалог: `kind` (`direct`/`group`), `created_at`, `last_message_at` |
| `dm_participants` | участники: `last_read_at`, `hidden_at` («удалить у себя»), `mute_email` |
| `dm_messages` | сообщения: `body`, `created_at`, `edited_at`, `deleted_at` (soft delete) |
| `dm_notifications` | очередь писем: `due_at`, `sent_at`, `sent_to` |
| `user_subscriptions` | подписки пользователя (сейчас: `new_books`) |

Ключевые индексы:

- `dm_messages_pending_uidx` — уникальность пары (`user_id`, `conversation_id`)
  среди **неотправленных** (`WHERE sent_at IS NULL`) уведомлений: не больше
  одного письма на диалог в очереди;
- `dm_messages(conversation_id, id)` — лента переписки и опрос новых;
- `user_subscriptions(user_id, kind)` — уникальность подписки.

Тип `direct` — один диалог на пару пользователей (`DMOpenWith` идемпотентен).
Тип `group` предусмотрен схемой, но интерфейсом пока не используется.

### Время сообщений (важно)

Все отметки времени (`created_at`, `last_read_at`, `due_at`) хранятся в
PostgreSQL как `TIMESTAMPTZ`, в SQLite — строка
`YYYY-MM-DD HH:MM:SS.mmm` (UTC; `DEFAULT strftime('%Y-%m-%d %H:%M:%f','now')`).
Миллисекунды обязательны: при точности до секунды ответ, отправленный в ту же
секунду, что и предыдущее сообщение, считался бы уже прочитанным.
Сравнения «новее/срок наступил» выполняются по unix-миллисекундам
(`dmMSExpr`: `EXTRACT(EPOCH …)` в PG, `julianday` в SQLite), наружу время
отдаётся строками RFC3339.

`DMSend` записывает сообщение и отметку прочтения отправителя **одним
значением** времени в одной транзакции. Время берётся как
`max(time.Now(), last_message_at)` (+1 мс при равенстве): часы хоста могут
отставать от БД, и без этого чужой ответ «не был бы новее» отметки
прочтения. Так гарантируется, что чужие сообщения всегда «новее» отметки

## Страницы и формы

Все маршруты требуют входа (`requireAuth`); посторонний пользователь для
чужого диалога получает `404`.

| Метод | Путь | Форма/параметры | Назначение |
|-------|------|-----------------|------------|
| GET | `/messages` | — | список диалогов + выбор получателя |
| POST | `/messages/new` | `peer=<id>` | начать/открыть диалог; редирект на `/messages/{id}` |
| GET | `/messages/{id}` | — | переписка |
| POST | `/messages/{id}/send` | `body` (≤ 4000 символов) | отправить сообщение |
| POST | `/messages/{id}/read` | `upto=<id>` (необязательно) | отметить прочитанным |
| POST | `/messages/{id}/hide` | — | удалить диалог у себя (`hidden_at`) |
| POST | `/messages/{id}/mute` | `mute=1`/`0` | вкл/выкл письма о диалоге |
| GET | `/messages/{id}/poll` | `?after=<id>` | JSON: новые сообщения (для «живого» обновления) |

POST-формы защищены CSRF (см. [security.md](../security.md)); ответы —
`303 See Other` с flash-сообщением `msg=ok|err`, ошибки — i18n-ключи
`messages.err_*`.

Сообщение обрезается до `store.DMMessageMaxLen` (4000) символов; пустое —
ошибка `messages.err_empty`.

### Ответ `/messages/{id}/poll`

```json
{
  "messages": [
    {"id": 41, "sender_id": 2, "body": "привет", "created_at": 1796000000000, "mine": false}
  ]
}
```

`after` — id последнего известного сообщения; возвращаются только более новые.

## Уведомления по e-mail о ЛС

1. При отправке сообщения (`handleMessageSend`) для собеседника ставится
   запись в `dm_notifications` с задержкой `dmNotifyDelay` (3 минуты).
2. Повторная отправка для той же пары (пользователь, диалог) **не создаёт
   дубль**: если запись уже в очереди и её срок раньше нового — срок
   сдвигается вперёд (`due_at` не «отодвигается» назад).
3. Фоновый цикл обслуживания (`maintenanceLoop`, см.
   [system-events.md](system-events.md)) вызывает `subscriptionsRun` →
   `sendDMNotifications` (раз в `maintInterval`).

Письмо отправляется, только если:

- экспорт SMTP включён и настроен;
- адрес получателя непустой (`users.email`);
- у получателя **есть непрочитанные** сообщения в этом диалоге
  (`count > 0` — считаются чужие сообщения после `last_read_at`);
- диалог не заглушён (`dm_participants.mute_email = false`) и не скрыт.

Письмо содержит имя собеседника, число непрочитанных, превью последнего
сообщения (до 120 символов) и ссылку на `/messages/{id}`. Язык — `users.pref_lang`.

Записи с пустым адресом или `count = 0` закрываются (`sent_at`), чтобы не
висеть в очереди. Отправка пишет событие `dm.notified` (info).

## Подписка на новинки

`user_subscriptions` (kind=`new_books`) включается в профиле
(`POST /settings/profile`, галочка `notify_new_books`, см.
[profile-settings.md](profile-settings.md)).

Сводка `sendNewBooksDigest` отправляется подписчикам с **подтверждённым**
адресом (`users.email_verified_at`), по настройкам:

| Настройка (`settings`) | По умолчанию | Смысл |
|------------------------|--------------|-------|
| `subscriptions.new_books_interval_hours` | 24 | интервал между сводками, ч |
| `subscriptions.new_books_period_days` | 1 | максимальное окно «новинок», дней |
| `subscriptions.new_books_last_ts` | — | unix ms прошлого прохода |

- первый проход только запоминает точку отсчёта (всю библиотеку не рассылает);
- если почта недоступна — отметка не двигается (сводка уйдёт позже);
- в письме до 10 книг (`newBooksShown`), остальные — «и ещё N»;
- отправка пишет событие `subscriptions.new_books_sent`.

## Проверка вручную

```shell
# Открыть диалог с пользователем id=2 (Basic-авторизация обходит CSRF)
curl -u root:password -i -X POST -d 'peer=2' http://localhost:8080/messages/new
# Отправить сообщение диалогу id=1
curl -u root:password -i -X POST -d 'body=привет' http://localhost:8080/messages/1/send
# Новые сообщения после id=0
curl -u root:password http://localhost:8080/messages/1/poll?after=0
```

## Код

- `internal/store/dm.go` — диалоги, сообщения, непрочитанные, очередь писем;
- `internal/store/subscriptions.go` — подписки и выборка новых книг
  (`BooksAddedSince`);
- `internal/admin/messages.go` — обработчики страниц ЛС;
- `internal/admin/notify.go` — фоновые рассылки (ЛС и новинки);
- `internal/mail/notify.go` — тексты писем;
- шаблоны — `internal/admin/templates/messages.html`, `message_thread.html`.

Тесты: `internal/store/dm_test.go` (хранилище: непрочитанные, очередь,
заглушение, подписки), `internal/admin/messages_test.go` (HTTP-сценарий).
