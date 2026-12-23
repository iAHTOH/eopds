# Документация EOPDS

EOPDS (Easy OPDS) — личная библиотека электронных книг на своём сервере:
каталог, веб-читалка, OPDS-доступ и выдача книг в мессенджерах. Версия
сборки указана в [`VERSION`](../VERSION) и в `/api/health`.

Этот файл — оглавление руководства: то же самое открывается в самом EOPDS
по адресу `/help` (в подменю «Каталоги»). Группы и порядок ссылок здесь
задают порядок глав в приложении.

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

- [Мастер установки](admin/install.md)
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
- [Тестовый стенд](deploy/hnas.md)
- [Исходные замеры](deploy/baseline-scan.md)
- [Сравнение режимов сканирования](deploy/scan-walk-vs-inpx.md)
- [Среда разработки на NAS](deploy/dev-env/README.md)

## Разработка

- [Архитектура и сборка](architecture.md)
- [Схема БД](db-schema.md)
- [Релизы](versioning.md)
- [Защита веб-форм](security.md)
- [Вклад в проект](contributing.md)
- [План развития](roadmap.md)
