# Документация EOPDS

EOPDS (Easy OPDS) — личная библиотека электронных книг на своём сервере:
каталог, веб-читалка, OPDS-доступ и выдача книг в мессенджерах. Версия
сборки указана в [`VERSION`](../VERSION) и в `/api/health`.

В приложении откройте «Каталоги → Руководство» или `/help`.
Для новой библиотеки начните с [установки](admin/install.md), затем
[добавьте книги](admin/scanner.md) и [создайте читателей](admin/users.md).
Если библиотека уже работает, откройте [каталог](guide/library.md)
или [подключите читалку по OPDS](guide/opds.md).
Вопросы и обсуждения — на [форуме поддержки EOPDS](https://eopds.ru/).

## Библиотека и чтение

- [Веб-каталог](guide/library.md)
- [Читалка](guide/reader.md)
- [Озвучка и голоса](guide/speech.md)
- [OPDS](guide/opds.md)
- [Экспорт EPUB](guide/epub.md)
- [Поиск и получение книг в Telegram](guide/telegram.md)
- [Поиск и получение книг в WhatsApp](guide/whatsapp.md)
- [Почта](guide/mail.md)
- [Личные сообщения](guide/messages.md)
- [Профиль и настройки](guide/profile-settings.md)

## Администрирование

- [Установка в Docker и первый запуск](admin/install.md)
- [Сканирование библиотеки](admin/scanner.md)
- [Роли и приглашения](admin/users.md)
- [Журнал приложения](admin/logging.md)
- [События системы](admin/system-events.md)
- [Обновление из интерфейса](admin/self-update.md)
- [Резервное копирование](admin/backup.md)
- [Команды eopds](admin/cli.md)
- [HTTP API](admin/api.md)
- [Локализация и темы](admin/i18n-themes.md)

## Развёртывание

- [Развёртывание в Docker](deploy/docker.md)
- [HTTPS-прокси перед EOPDS](deploy/proxy.md)
- [Настройки сервера](deploy/configuration.md)
- [Публичное демо](deploy/demo.md)
- [Коллекция книг для демо](deploy/demo-books.md)

## Разработка

- [Архитектура и сборка](architecture.md)
- [Схема БД](db-schema.md)
- [Релизы](versioning.md)
- [Защита веб-форм](security.md)
- [Вклад в проект](contributing.md)
- [План развития](roadmap.md)

### Материалы репозитория

Архив замеров: [бывший тестовый стенд](deploy/hnas.md),
[первый обход](deploy/baseline-scan.md), [сравнение с INPX](deploy/scan-walk-vs-inpx.md).
Для разработки на NAS: [отдельное окружение](deploy/dev-env/README.md).
