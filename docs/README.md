# Документация EOPDS

EOPDS (Easy OPDS) — личная библиотека электронных книг на своём сервере:
каталог, веб-читалка, OPDS-доступ и выдача книг в мессенджерах. Версию
сборки смотрите в файле [`VERSION`](../VERSION) и в `/api/health`.

## Запуск и обслуживание

- [Развёртывание в Docker](deploy/docker.md), [настройки сервера](deploy/configuration.md) и [публичное демо](deploy/demo.md).
- [Мастер установки](go/install.md) и [обновление из интерфейса](go/self-update.md).
- [Сканирование](go/scanner.md), [журнал приложения](go/logging.md) и [события системы](go/system-events.md).
- [Тестовый стенд](deploy/hnas.md), [исходные замеры](deploy/baseline-scan.md) и [сравнение режимов сканирования](deploy/scan-walk-vs-inpx.md).

## Библиотека и пользователи

- [Веб-каталог](go/library.md), [читалка](go/reader.md), [озвучка и голоса](go/speech.md), [OPDS](go/opds.md) и [экспорт EPUB](go/epub.md).
- [Поиск и получение книг в Telegram](go/telegram.md).
- [Поиск и получение книг в WhatsApp](go/whatsapp.md).
- [Профиль и настройки](go/profile-settings.md), [роли и приглашения](go/users.md), [почта](go/mail.md) и [личные сообщения](go/messages.md).

## Разработка

- [Архитектура и сборка](architecture.md), [HTTP-маршруты](go/api.md), [схема БД](db-schema.md) и [релизы](versioning.md).
- [Локализация и темы](go/i18n-themes.md), [вклад в проект](contributing.md) и [среда разработки на NAS](deploy/dev-env/README.md).
- [Защита веб-форм](security.md), [политика безопасности](../SECURITY.md) и [план развития](roadmap.md).
