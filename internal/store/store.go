// Package store изолирует SQL для SQLite и PostgreSQL. HTTP-обработчики используют интерфейс Store.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"

	_ "github.com/jackc/pgx/v5/stdlib" // postgres driver "pgx"
	_ "modernc.org/sqlite"             // sqlite driver "sqlite"

	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/platform/migrate"
)

// Ошибки уровня store.
var (
	// ErrNotFound — запись не найдена.
	ErrNotFound = errors.New("store: not found")
	// ErrRootExists — root-админ уже создан (уникальность is_root).
	ErrRootExists = errors.New("store: root admin already exists")
)

type Store interface {
	// LibraryRoot returns the fixed base of legacy relative book paths.
	LibraryRoot() string
	// SchemaVersion возвращает текущую версию схемы.
	SchemaVersion(ctx context.Context) (int, error)

	// IsInstalled сообщает, выполнен ли мастер установки (есть root-админ).
	IsInstalled(ctx context.Context) (bool, error)

	// CreateRootAdmin создаёт единственного root-администратора.
	CreateRootAdmin(ctx context.Context, username, passwordHash, email string) (int64, error)

	// GetUserByUsername ищет пользователя по логину.
	GetUserByUsername(ctx context.Context, username string) (*User, error)

	// GetUserByID возвращает пользователя по id (ErrNotFound, если нет).
	GetUserByID(ctx context.Context, id int64) (*User, error)
	// GetUserByEmail ищет пользователя по адресу почты (без учёта регистра).
	// ErrNotFound, если адрес не закреплён ни за одним пользователем.
	GetUserByEmail(ctx context.Context, email string) (*User, error)

	// ListUsers возвращает всех пользователей.
	ListUsers(ctx context.Context) ([]User, error)

	// SetUserPasswordHash обновляет хеш пароля пользователя по id.
	SetUserPasswordHash(ctx context.Context, id int64, passwordHash string) error
	// SetUserPasswordAndRevokeSessions атомарно обновляет хеш пароля,
	// сбрасывает must_change_password и отзывает все сессии пользователя,
	// кроме keepSession ('' — все).
	SetUserPasswordAndRevokeSessions(ctx context.Context, id int64, passwordHash, keepSession string) error

	// Управление пользователями (админка). Права проверяет HTTP-слой.
	// CreateManagedUser — создать пользователя, заведённого админом/модератором
	// (mustChange — требовать смену пароля при входе).
	CreateManagedUser(ctx context.Context, username, email, passwordHash, role string, mustChange bool) (int64, error)
	// SetUserRole меняет роль (root — нельзя).
	SetUserRole(ctx context.Context, id int64, role string) error
	// SetUserActive включает/выключает пользователя (root — нельзя).
	SetUserActive(ctx context.Context, id int64, active bool) error
	// SetUserPasswordManaged задаёт новый пароль (и флаг must_change), отзывая сессии.
	SetUserPasswordManaged(ctx context.Context, id int64, passwordHash string, mustChange bool, keepSession string) error
	// ClearMustChangePassword сбрасывает флаг принудительной смены пароля.
	ClearMustChangePassword(ctx context.Context, id int64) error
	// DeleteUser удаляет пользователя и его сессии (root — нельзя).
	DeleteUser(ctx context.Context, id int64) error

	// Приглашения в библиотеку по e-mail.
	// CreateInvite сохраняет приглашение (только хеш токена), возвращает id.
	CreateInvite(ctx context.Context, inv Invite) (string, error)
	// GetInviteByHash — действующее приглашение по хешу (ErrInviteNotFound).
	GetInviteByHash(ctx context.Context, tokenHash string) (Invite, error)
	// MarkInviteAccepted помечает приглашение принятым.
	MarkInviteAccepted(ctx context.Context, id string) error
	// DeleteInvitesByEmail удаляет непринятые приглашения для адреса.
	DeleteInvitesByEmail(ctx context.Context, email string) error

	// UpdateProfile обновляет редактируемые поля профиля (имя, email,
	// предпочтения). Логин, роль и allow_adult здесь не меняются.
	UpdateProfile(ctx context.Context, p ProfileUpdate) error
	SetOPDSFormat(ctx context.Context, id int64, format string) error

	// SetUserAvatar устанавливает имя файла аватара ('' — удалить).
	SetUserAvatar(ctx context.Context, id int64, avatar string) error

	// SetEmailVerified помечает текущий адрес пользователя подтверждённым
	// (ts — время подтверждения, unix ms). Привязка к адресу: если адрес
	// успел смениться, отметка не ставится. true означает новое подтверждение.
	SetEmailVerified(ctx context.Context, id int64, email string, ts int64) (bool, error)
	// ClearEmailVerified сбрасывает отметку подтверждения адреса.
	ClearEmailVerified(ctx context.Context, id int64) error

	// ImportBook вставляет/обновляет книгу со связями (idempotent).
	ImportBook(ctx context.Context, b IngestBook) (IngestResult, error)

	// ImportBooks пакетно импортирует книги в одной транзакции (per-book SAVEPOINT).
	ImportBooks(ctx context.Context, books []IngestBook) (BatchResult, error)

	// UserDataDump собирает снимок пользовательских данных для резервной
	// копии: всё, что внесли люди, без книг и результатов сканирования.
	UserDataDump(ctx context.Context) (*UserData, error)
	// RestoreUserData сносит базу и заливает в неё снимок пользовательских
	// данных (книги создаются скелетами до сканирования).
	RestoreUserData(ctx context.Context, data *UserData) error

	// ClearLibrary полностью очищает каталог книг (книги, авторы, серии,
	// жанры, каталоги + связи/производные). Пользователи и настройки — сохраняются.
	ClearLibrary(ctx context.Context) (ClearResult, error)
	// ClearLibraryProgress — как ClearLibrary, но сообщает об этапах очистки
	// (для плашки прогресса в UI). onStage может быть nil.
	ClearLibraryProgress(ctx context.Context, onStage func(stage string)) (ClearResult, error)

	// ResetIngestCaches сбрасывает кэши импорта (каталоги и справочники).
	// Вызывается в начале скана и после очистки библиотеки: закэшированные
	// id после таких операций могут стать недействительными.
	ResetIngestCaches()

	// ClearCachedMetadata сбрасывает кеш производных метаданных книг:
	// обложки (записи и файлы), аннотации (annotation = NULL,
	// annotation_loaded = NULL) и переводчика (translator = NULL).
	// Сами книги, авторы, жанры и серии не затрагиваются: значения
	// дочитаются из файлов при следующем открытии карточки.
	// onProgress вызывается после каждой порции (может быть nil).
	ClearCachedMetadata(onProgress func(CacheProgress)) (ClearCacheResult, error)

	// CacheSize возвращает текущий размер кеша метаданных (файлы обложек,
	// объём аннотаций, число записей) — для показа рядом с кнопкой очистки.
	CacheSize() CacheSize

	// PreloadIngestCaches заранее читает справочники в кэш импорта, чтобы
	// не делать SELECT на каждую первую встречу автора/жанра во время скана.
	// Это оптимизация: при ошибке импорт продолжит работать без неё.
	PreloadIngestCaches(ctx context.Context) error
	// PruneCatalogs удаляет пустые каталоги (без книг и детей); возвращает число.
	PruneCatalogs(ctx context.Context) (int64, error)

	// ScanFiles возвращает отпечатки (size,mtime) прочитанных файлов/архивов.
	ScanFiles(ctx context.Context) (map[string]FileFingerprint, error)
	// SaveScanFiles сохраняет отпечатки пачки файлов (upsert по path).
	SaveScanFiles(ctx context.Context, files map[string]FileFingerprint) error
	ForgetScanFiles(ctx context.Context, paths []string) error
	// ClearScanFiles удаляет все отпечатки (при очистке библиотеки).
	ClearScanFiles(ctx context.Context) error
	// Каталоги.
	ListRootCatalogs(ctx context.Context) ([]Catalog, error)
	GetCatalog(ctx context.Context, id int64) (Catalog, error)
	ListChildCatalogs(ctx context.Context, parentID int64) ([]Catalog, error)
	ListBooksInCatalog(ctx context.Context, catalogID int64, page, size int) (LibraryPage, error)
	// SuggestBooks — быстрые подсказки для автопоиска (by: title|author|series).
	SuggestBooks(ctx context.Context, q, by string, limit int) ([]LibraryBook, error)
	// BookFile открывает файл книги (на диске или в ZIP) для скачивания.
	BookFile(ctx context.Context, id int64) (BookSource, error)
	// AddToShelf добавляет книгу на полку пользователя (обновляет last_read_at).
	AddToShelf(ctx context.Context, userID, bookID int64) error
	// SaveReadingProgress сохраняет позицию чтения в онлайн-читалке.
	SaveReadingProgress(ctx context.Context, userID, bookID int64, position string) error
	// ReadingProgress возвращает сохранённую позицию чтения ("" если нет).
	ReadingProgress(ctx context.Context, userID, bookID int64) (string, error)
	// ShelfBooks — книги на полке пользователя (последние сверху), постранично.
	ShelfBooks(ctx context.Context, userID int64, page, size int) (LibraryPage, error)
	ShelfPreview(ctx context.Context, userID int64) ([]LibraryBook, error)
	// RemoveFromShelf убирает книгу с полки пользователя.
	RemoveFromShelf(ctx context.Context, userID, bookID int64) error
	// CountShelf — число книг на полке пользователя.
	CountShelf(ctx context.Context, userID int64) (int64, error)
	// UserBookStates — отметка «на полке» и прогресс чтения по списку книг.
	UserBookStates(ctx context.Context, userID int64, bookIDs []int64) (map[int64]UserBookState, error)
	// ContinueReading — начатые книги на полке пользователя (последние открытые).
	ContinueReading(ctx context.Context, userID int64, limit int) ([]LibraryBook, error)
	// AddBookmark, ListBookmarks, DeleteBookmark — именные закладки в читалке.
	AddBookmark(ctx context.Context, userID, bookID int64, position, note string) (int64, error)
	ListBookmarks(ctx context.Context, userID, bookID int64) ([]Bookmark, error)
	DeleteBookmark(ctx context.Context, userID, bookID, id int64) error

	// SetSetting сохраняет системную настройку (key/value).
	SetSetting(ctx context.Context, key, value string, updatedBy int64) error
	// GetSetting читает настройку; ErrNotFound, если нет.
	GetSetting(ctx context.Context, key string) (string, error)

	// GetBranding читает брендирование сайта (пустые значения, если не задано).
	GetBranding(ctx context.Context) (Branding, error)
	// BrandingLogo возвращает загруженный логотип и его MIME-тип (ErrNotFound,
	// если свой логотип не задан).
	BrandingLogo(ctx context.Context) ([]byte, string, error)
	// SaveBrandingTexts сохраняет название, подпись и текст главной страницы.
	SaveBrandingTexts(ctx context.Context, b Branding, updatedBy int64) error
	// SetBrandingLogo сохраняет логотип (пустые data/etag удаляют его).
	SetBrandingLogo(ctx context.Context, data []byte, typ, etag string, updatedBy int64) error
	// SetBrandingHero фиксирует метаданные картинки главной (0 — удалена).
	SetBrandingHero(ctx context.Context, updatedAt int64, w, h int, updatedBy int64) error

	// GetMailSettings возвращает настройки SMTP (пустые, если не заданы).
	GetMailSettings(ctx context.Context) (MailSettings, error)
	// SaveMailSettings сохраняет настройки SMTP (одна строка id=1).
	SaveMailSettings(ctx context.Context, m MailSettings, updatedBy int64) error
	// AddMailSent добавляет запись журнала отправок, возвращает id.
	AddMailSent(ctx context.Context, m MailSent) (int64, error)
	// UpdateMailSent меняет статус/ошибку/идентификатор письма.
	UpdateMailSent(ctx context.Context, id int64, status, errMsg, messageID string) error
	// ListMailSent возвращает последние limit записей журнала (новые сверху).
	ListMailSent(ctx context.Context, limit int) ([]MailSent, error)
	// ClearMailSent очищает журнал отправок.
	ClearMailSent(ctx context.Context) error

	// CreateEmailToken сохраняет хеш токена (reset_password|verify_email).
	CreateEmailToken(ctx context.Context, t EmailToken) (int64, error)
	// GetEmailToken ищет действующий токен по хешу (не истёк и не использован).
	GetEmailToken(ctx context.Context, tokenHash, kind string) (EmailToken, error)
	// ActiveEmailToken возвращает самый свежий действующий токен пользователя
	// указанного вида (ErrNotFound, если нет).
	ActiveEmailToken(ctx context.Context, userID int64, kind string) (EmailToken, error)
	// UsedEmailToken находит уже использованный токен по хешу
	// (ErrNotFound, если нет). Для идемпотентных повторных переходов по ссылке.
	UsedEmailToken(ctx context.Context, tokenHash, kind string) (EmailToken, error)
	// UseEmailToken помечает токен использованным (идемпотентно).
	UseEmailToken(ctx context.Context, id int64) error
	// DeleteEmailTokens удаляет все токены пользователя указанного вида.
	DeleteEmailTokens(ctx context.Context, userID int64, kind string) error
	// PurgeEmailTokens удаляет истёкшие и использованные токены,
	// возвращая число удалённых строк.
	PurgeEmailTokens(ctx context.Context) (int64, error)

	// Личные сообщения (ЛС): диалоги, участники, сообщения.
	//
	// DMUnreadCount — общее число непрочитанных (для бейджа в шапке).
	DMUnreadCount(ctx context.Context, userID int64) (int64, error)
	// DMListConversations — диалоги пользователя, последние сверху.
	DMListConversations(ctx context.Context, userID int64) ([]DMConversation, error)
	// DMConversationInfo — диалог глазами пользователя (ErrNotFound, если он
	// не участник).
	DMConversationInfo(ctx context.Context, convID, userID int64) (DMConversationView, error)
	// DMMessages — сообщения диалога; afterID > 0 — только новые.
	DMMessages(ctx context.Context, convID, userID, afterID int64, limit int) ([]DMMessage, error)
	// DMOpenWith — открыть/создать диалог 1-на-1 (id диалога).
	DMOpenWith(ctx context.Context, userID, peerID int64) (int64, error)
	// DMSend — добавить сообщение (id сообщения).
	DMSend(ctx context.Context, convID, userID int64, body string) (int64, error)
	// DMMarkRead — отметить диалог прочитанным по сообщение uptoID (0 — всё).
	DMMarkRead(ctx context.Context, convID, userID, uptoID int64) error
	// DMHide — скрыть диалог у пользователя («удалить у себя»).
	DMHide(ctx context.Context, convID, userID int64) error
	// DMSetMuteEmail — включить/выключить письма о диалоге.
	DMSetMuteEmail(ctx context.Context, convID, userID int64, mute bool) error
	// DMAddNotification — запланировать письмо о непрочитанных (одно на диалог).
	DMAddNotification(ctx context.Context, userID, convID int64, delay time.Duration) error
	// DMDueNotifications — очередь писем ЛС, готовых к отправке.
	DMDueNotifications(ctx context.Context, limit int) ([]DMDueNotification, error)
	DMDueTelegramNotifications(ctx context.Context, limit int) ([]DMDueNotification, error)
	DMAddTelegramNotification(ctx context.Context, userID, convID int64, delay time.Duration) error
	DMAddWhatsAppNotification(ctx context.Context, userID, convID int64, delay time.Duration) error
	DMDueWhatsAppNotifications(ctx context.Context, bot string, limit int) ([]DMDueNotification, error)
	// DMMarkNotificationSent — закрыть запись очереди (errorText — итог).
	DMMarkNotificationSent(ctx context.Context, id int64, errorText string) error

	// Подписки на уведомления.
	// SetSubscription — включить/выключить подписку (kind: new_books).
	SetSubscription(ctx context.Context, userID int64, kind string, on bool) error
	SetTelegramSubscriptions(ctx context.Context, userID int64, dm, newBooks bool) error
	TelegramDigestRecipients(ctx context.Context, cutoff int64) ([]TelegramDigestRecipient, error)
	MarkTelegramDigest(ctx context.Context, recipient TelegramDigestRecipient, nowMS int64) error
	SetWhatsAppSubscriptions(ctx context.Context, userID int64, bot string, dm, newBooks bool) error
	WhatsAppDigestRecipients(ctx context.Context, bot string, cutoff int64) ([]WhatsAppDigestRecipient, error)
	MarkWhatsAppDigest(ctx context.Context, recipient WhatsAppDigestRecipient, nowMS int64) error
	// GetSubscriptions — включённые подписки пользователя.
	GetSubscriptions(ctx context.Context, userID int64) (map[string]bool, error)
	// SubscriptionRecipients — получатели сводки по подписке kind.
	SubscriptionRecipients(ctx context.Context, kind string) ([]SubscriptionRecipient, error)

	// AddDownload фиксирует факт скачивания книги (для аналитики/статистики).
	AddDownload(ctx context.Context, bookID, userID int64, format string) error

	// SetBookRating сохраняет/обновляет оценку пользователя (score 0..10 = 0..5 звёзд с половинками).
	SetBookRating(ctx context.Context, bookID, userID int64, score int) error
	// BookRatingSummary — агрегат оценок книги (число, среднее в звёздах) и оценка пользователя.
	BookRatingSummary(ctx context.Context, bookID, userID int64) (RatingSummary, error)
	// AddBookComment добавляет отзыв, возвращает его id.
	AddBookComment(ctx context.Context, bookID, userID int64, body string) (int64, error)
	// BookComments — отзывы к книге (новые сверху); флаг CanDelete — по viewer.
	BookComments(ctx context.Context, bookID int64, limit int, viewerID int64, viewerIsModerator bool) ([]BookComment, error)
	// DeleteBookComment удаляет отзыв (свой; модератор — любой при byModerator).
	DeleteBookComment(ctx context.Context, commentID, userID int64, byModerator bool) error

	// AddSystemEvent вставляет сообщение системы и ротирует журнал до maxRows.
	AddSystemEvent(ctx context.Context, e SystemEvent, maxRows int) error
	// SystemEvents возвращает последние limit сообщений (новые сверху).
	SystemEvents(ctx context.Context, limit int) ([]SystemEvent, error)
	// SystemEventsByActor возвращает последние limit сообщений автора actor (новые сверху).
	SystemEventsByActor(ctx context.Context, actor string, limit int) ([]SystemEvent, error)
	// CountSystemEvents — число хранимых сообщений системы.
	CountSystemEvents(ctx context.Context) (int64, error)
	// ClearSystemEvents очищает журнал сообщений системы.
	ClearSystemEvents(ctx context.Context) error

	// Ключи содержимого книг (internal/media/contentkey): по ним книга
	// опознаётся после переименования и переезда, и по ним же она
	// сопоставляется при восстановлении резервной копии.
	// ContentKeysPending — сколько книг ещё без ключа.
	ContentKeysPending(ctx context.Context) (int64, error)
	// BackfillContentKeys считает ключи для книг без ключа (limit > 0
	// ограничивает число книг за вызов); дубликаты схлопываются.
	BackfillContentKeys(ctx context.Context, limit int, onProgress func(done, total int)) (ContentKeyStats, error)
	// EnsureContentKeys досчитывает ключи для указанных книг.
	EnsureContentKeys(ctx context.Context, ids []int64) (ContentKeyStats, error)

	// Stats возвращает сводную статистику для дашборда.
	Stats(ctx context.Context) (Stats, error)
	// ListBooks возвращает страницу книг по фильтру (алфавит/автор/серия/жанр).
	ListBooks(ctx context.Context, f BooksFilter, page, size int) (LibraryPage, error)
	// SearchBooks ищет книги по подстроке названия, постранично.
	SearchBooks(ctx context.Context, q string, page, size int) (LibraryPage, error)
	// GetBook возвращает книгу со связями по id.
	GetBook(ctx context.Context, id int64) (LibraryBook, error)
	// LoadBookMetadata дочитывает и сохраняет недостающую аннотацию и переводчика.
	LoadBookMetadata(ctx context.Context, book *LibraryBook) error
	// BookCover возвращает обложку книги (ленивое извлечение из файла, кэш).
	BookCover(ctx context.Context, id int64) (Cover, error)
	BookThumbnail(ctx context.Context, id int64) (Cover, error)
	// BookAlphabet/AuthorAlphabet/SeriesAlphabet — алфавитные указатели.
	BookAlphabet(ctx context.Context) ([]AlphabetItem, error)
	AuthorAlphabet(ctx context.Context) ([]AlphabetItem, error)
	SeriesAlphabet(ctx context.Context) ([]AlphabetItem, error)
	// ListAuthors/ListSeries/ListGenres — постраничные списки сущностей.
	ListAuthors(ctx context.Context, prefix string, page, size int) ([]NamedItem, int64, error)
	ListSeries(ctx context.Context, prefix string, page, size int) ([]NamedItem, int64, error)
	SearchAuthors(ctx context.Context, query string, page, size int) ([]NamedItem, int64, error)
	SuggestAuthors(ctx context.Context, query string, limit int) ([]AuthorRef, error)
	GenreCatalogue(ctx context.Context, includeEmpty bool) ([]GenreGroup, error)
	SaveGenre(ctx context.Context, genre Genre) error
	AddGenreAlias(ctx context.Context, code string, id int64) error
	SetBookGenres(ctx context.Context, bookID int64, ids []int64) error
	// EntityName — название автора/серии/жанра по id (kind: author|series|genre).
	EntityName(ctx context.Context, kind string, id int64) (string, error)
	RandomBook(ctx context.Context) (LibraryBook, error)
	// InvalidateLibraryCache сбрасывает производные данные каталога.
	InvalidateLibraryCache()
	StartPageCache()
	RecentBooks(ctx context.Context, limit int) ([]LibraryBook, error)
	// BooksAddedSince — книги, добавленные после момента since (unix ms).
	BooksAddedSince(ctx context.Context, since int64, limit int) ([]LibraryBook, error)
	// LatestBooks — книги, последние добавленные сверху (id DESC), постранично.
	LatestBooks(ctx context.Context, page, size int) (LibraryPage, error)
	// BookDownloadCount — число скачиваний книги (таблица downloads).
	BookDownloadCount(ctx context.Context, bookID int64) (int64, error)
	// PopularBooks — книги по популярности (kind: downloads|rating), постранично.
	PopularBooks(ctx context.Context, kind string, page, size int, asc bool) (LibraryPage, error)
	// PrefixIndex — префиксный алфавитный указатель (table,col,length,prefix,lang).
	PrefixIndex(ctx context.Context, table, col string, length int, prefix string, lang int) ([]AlphabetItem, error)
	// BookByPrefixIndex — указатель книг по префиксу.
	BookByPrefixIndex(ctx context.Context, length int, prefix string, lang int) ([]AlphabetItem, error)
	// exact — совпадение полного ключа для короткой строки на вложенной ступени.
	ListBooksByPrefix(ctx context.Context, prefix string, exact bool, page, size int) (LibraryPage, error)
	ListAuthorsByPrefix(ctx context.Context, prefix string, exact bool, page, size int) ([]NamedItem, int64, error)
	ListSeriesByPrefix(ctx context.Context, prefix string, exact bool, page, size int) ([]NamedItem, int64, error)

	// CreateSession создаёт сессию пользователя.
	CreateSession(ctx context.Context, id string, userID int64, expiresAt time.Time) error
	// GetSessionUser возвращает пользователя активной сессии (ErrNotFound).
	GetSessionUser(ctx context.Context, id string) (*User, error)
	// DeleteSession удаляет сессию (logout).
	DeleteSession(ctx context.Context, id string) error
	// DeleteUserSessionsExcept удаляет все сессии пользователя, кроме keepID
	// ('' — все). Возвращает число удалённых. Для «выйти со всех устройств».
	DeleteUserSessionsExcept(ctx context.Context, userID int64, keepID string) (int64, error)
	// PurgeExpiredSessions удаляет истёкшие сессии.
	PurgeExpiredSessions(ctx context.Context) error

	// Привязка Telegram к учётной записи EOPDS.
	TelegramID(ctx context.Context, userID int64) (int64, error)
	SaveTelegramLink(ctx context.Context, userID int64, hash string, expiresAt time.Time) error
	ClaimTelegramLink(ctx context.Context, telegramID int64, hash string) error
	UnlinkTelegram(ctx context.Context, userID int64) error
	TelegramUser(ctx context.Context, telegramID int64) (*User, error)
	WhatsAppLink(ctx context.Context, userID int64) (string, error)
	SaveWhatsAppLink(ctx context.Context, userID int64, bot, hash string, expires time.Time) error
	ClaimWhatsAppLink(ctx context.Context, bot, chat, sender, alt, hash string) error
	WhatsAppUser(ctx context.Context, bot, sender, alt string) (*User, error)
	UnlinkWhatsApp(ctx context.Context, userID int64) error

	// Ping проверяет соединение с БД.
	Ping(ctx context.Context) error

	// Close закрывает БД.
	Close() error
}

type Stats struct {
	Books   int64
	Authors int64
	Series  int64
	Users   int64
}

type User struct {
	ID           int64
	Username     string
	DisplayName  string // имя для приветствия ('' — использовать Username)
	Email        *string
	PasswordHash string
	Role         string
	IsRoot       bool
	IsActive     bool
	// Avatar — имя файла аватара в /config/avatars/ ('' — нет аватара).
	Avatar string
	// AllowAdult — разрешён показ книг 18+ (правит модератор/админ).
	AllowAdult bool
	// MustChangePassword — пароль задан админом/модератором; при следующем
	// входе пользователь обязан сменить его (миграция 12).
	MustChangePassword bool
	// EmailVerifiedAt — время подтверждения адреса почты (unix ms; 0 — не подтверждён).
	// Сбрасывается при любой смене адреса (см. UpdateProfile).
	EmailVerifiedAt int64
	// Предпочтения по умолчанию ('' — из запроса/сессии).
	PrefLang     string // ru/en
	PrefTheme    string // light/dark
	OPDSFormat   string // preferred acquisition format for OPDS
	ReadFont     string // шрифт читалки
	ReadFontSize int    // размер, % (0 — по умолчанию)
	// ReadVoice — голос серверного синтеза речи, выбранный читателем в
	// профиле ('' — голос из настроек сервера, см. «Озвучка»).
	ReadVoice string
	// CreatedAt — строка в формате RFC3339 (одинаково для PG/SQLite).
	CreatedAt string
}

// NameForGreeting возвращает имя для приветствия: DisplayName, иначе Username.
func (u *User) NameForGreeting() string {
	if strings.TrimSpace(u.DisplayName) != "" {
		return u.DisplayName
	}
	return u.Username
}

type DBStore struct {
	libraryUserID atomic.Int64
	db            *sql.DB
	kind          config.DBType
	libRoot       string // корень коллекции для чтения файлов книг (напр. /books)
	cacheDir      string // каталог кэша обложек (напр. /config/covers)

	// Кэши импорта на время скана: справочники и каталоги живут дольше
	// пачки (500 книг) и должны переиспользоваться между пачками.
	// Привязаны к соединению (а не глобальны), чтобы не протекать между
	// разными базами и сбрасываться вместе с ними.
	cacheMu  sync.RWMutex
	catalogs map[string]int64 // path -> id
	authors  map[string]int64 // full_name -> id
	series   map[string]int64 // title -> id
	genreMu  sync.RWMutex     // serializes dictionary and manual edits with import

	randomBooks    queryCache[struct{}, []LibraryBook]
	randomBookSeen atomic.Int64
	recentBooks    queryCache[int, []LibraryBook]
	rootCatalogs   queryCache[struct{}, []Catalog]
	prefixCounts   queryCache[prefixCacheKey, []AlphabetItem]
	rootPrefixes   queryCache[prefixCacheKey, []AlphabetItem]
	branding       queryCache[struct{}, Branding]
	coverWork      singleflight.Group
	thumbnailMu    sync.Mutex
	prefetchMu     sync.Mutex
	pageWarmMu     sync.Mutex
	pageWarmCancel context.CancelFunc
	pageWarmDone   chan struct{}
	pageWarmWake   chan struct{}
	pageWarmClosed bool
}

func (s *DBStore) initIngestCaches() {
	s.cacheMu.Lock()
	s.catalogs = make(map[string]int64)
	s.authors = make(map[string]int64)
	s.series = make(map[string]int64)
	s.cacheMu.Unlock()
}

// ResetIngestCaches очищает кэши импорта (начало скана, очистка библиотеки).
func (s *DBStore) ResetIngestCaches() {
	s.initIngestCaches()
}

// PreloadIngestCaches заранее читает справочники (authors, series)
// и каталоги в кэш импорта. Один запрос на справочник вместо десятков
// тысяч SELECT-ов по ходу скана: авторов ~15k, и без предзагрузки каждый
// первый встреченный автор стоил round-trip в БД.
//
// Ошибки только логируются вызывающей стороной: предзагрузка — оптимизация,
// при сбое импорт продолжит работать через обычный SELECT ... ON CONFLICT.
func (s *DBStore) PreloadIngestCaches(ctx context.Context) error {
	type ent struct{ q, kind string }
	for _, e := range []ent{
		{"SELECT full_name, id FROM authors", "authors"},
		{"SELECT title, id FROM series", "series"},
		{"SELECT path, id FROM catalogs", "catalogs"},
	} {
		rows, err := s.db.QueryContext(ctx, e.q)
		if err != nil {
			return fmt.Errorf("store: preload %s: %w", e.kind, err)
		}
		dict := make(map[string]int64, 16*1024)
		for rows.Next() {
			var k string
			var id int64
			if err := rows.Scan(&k, &id); err != nil {
				_ = rows.Close()
				return fmt.Errorf("store: preload %s: scan: %w", e.kind, err)
			}
			dict[k] = id
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("store: preload %s: rows: %w", e.kind, err)
		}
		_ = rows.Close()

		s.cacheMu.Lock()
		switch e.kind {
		case "authors":
			s.authors = dict
		case "series":
			s.series = dict
		default:
			s.catalogs = dict
		}
		s.cacheMu.Unlock()
	}
	return nil
}

func openDB(cfg config.Config) (*sql.DB, error) {
	switch cfg.DBType {
	case config.DBPostgres:
		db, err := sql.Open("pgx", cfg.PostgresDSN())
		if err != nil {
			return nil, fmt.Errorf("store: open postgres: %w", err)
		}
		db.SetMaxOpenConns(10)
		db.SetMaxIdleConns(5)
		db.SetConnMaxLifetime(time.Hour)
		return db, nil
	case config.DBSQLite:
		db, err := sql.Open("sqlite", cfg.SQLiteDSN())
		if err != nil {
			return nil, fmt.Errorf("store: open sqlite: %w", err)
		}
		// SQLite: один писатель; ограничим пул для предсказуемости.
		db.SetMaxOpenConns(1)
		return db, nil
	default:
		return nil, fmt.Errorf("store: unsupported DB type %q", cfg.DBType)
	}
}

func migrateDialect(kind config.DBType) migrate.Dialect {
	if kind == config.DBSQLite {
		return migrate.DialectSQLite
	}
	return migrate.DialectPostgres
}

// Open открывает БД, применяет миграции и возвращает Store.
// Если БД недоступна — возвращает ошибку (вызывающая сторона решает, что делать).
func Open(ctx context.Context, cfg config.Config, log migrate.Logger) (Store, error) {
	db, err := openDB(cfg)
	if err != nil {
		return nil, err
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: ping: %w", err)
	}

	if err := applyMigrations(ctx, db, cfg.DBType, log); err != nil {
		_ = db.Close()
		return nil, err
	}

	st := &DBStore{
		db:       db,
		kind:     cfg.DBType,
		libRoot:  cfg.LibraryRoot(),
		cacheDir: filepath.Join(cfg.ConfigDir, "covers"),
	}
	// Сохраняем базу относительных путей один раз: порядок каталогов
	// сканирования может измениться между запусками.
	const libraryRootKey = "scan.library_root"
	q := st.bind("INSERT INTO settings (key, value) VALUES (%s, %s) ON CONFLICT (key) DO NOTHING", 2)
	if _, err := db.ExecContext(ctx, q, libraryRootKey, st.libRoot); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: initialize library root: %w", err)
	}
	st.libRoot, err = st.GetSetting(ctx, libraryRootKey)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: load library root: %w", err)
	}
	st.initIngestCaches()
	return st, nil
}

func (s *DBStore) LibraryRoot() string { return s.libRoot }

// applyMigrations применяет миграции под блокировкой.
func applyMigrations(ctx context.Context, db *sql.DB, kind config.DBType, log migrate.Logger) error {
	unlock, err := lockMigrations(ctx, db, kind)
	if err != nil {
		return err
	}
	defer unlock()

	if _, err := migrate.Apply(ctx, db, migrateDialect(kind), log); err != nil {
		return err
	}
	return nil
}

// lockMigrations захватывает блокировку миграций.
// PostgreSQL — advisory lock; SQLite — сериализация через один коннект (MaxOpenConns=1).
func lockMigrations(ctx context.Context, db *sql.DB, kind config.DBType) (func(), error) {
	if kind != config.DBPostgres {
		// SQLite с MaxOpenConns(1) выполняет операции последовательно.
		return func() {}, nil
	}
	const lockKey = 0x656f7064 // "eopd"
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: migration lock conn: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", lockKey); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("store: pg_advisory_lock: %w", err)
	}
	return func() {
		_, _ = conn.ExecContext(context.Background(), "SELECT pg_advisory_unlock($1)", lockKey)
		_ = conn.Close()
	}, nil
}

func (s *DBStore) SchemaVersion(ctx context.Context) (int, error) {
	return migrate.CurrentVersion(ctx, s.db, migrateDialect(s.kind))
}

func (s *DBStore) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

// Stats возвращает количество книг, авторов, серий и пользователей.
// Пустая/незаполненная БД даёт нули; ошибка только при сбое запроса.
func (s *DBStore) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	queries := []struct {
		q   string
		dst *int64
	}{
		{"SELECT COUNT(*) FROM books", &st.Books},
		{"SELECT COUNT(*) FROM authors", &st.Authors},
		{"SELECT COUNT(*) FROM series", &st.Series},
		{"SELECT COUNT(*) FROM users", &st.Users},
	}
	for _, item := range queries {
		if err := s.db.QueryRowContext(ctx, item.q).Scan(item.dst); err != nil {
			return Stats{}, fmt.Errorf("store: stats: %w", err)
		}
	}
	return st, nil
}

func (s *DBStore) Close() error {
	s.stopPageCache()
	return s.db.Close()
}

// DB возвращает нижележащий *sql.DB.
//
// Нужен тестам и диагностике: некоторые операции (например, прямой
// UPDATE закешированных метаданных) сознательно не входят в интерфейс
// Store, а проверить их результат требуется. В коде сервиса использовать
// не следует — там есть типизированные методы.
func (s *DBStore) DB() *sql.DB {
	return s.db
}

// ph возвращает placeholder для N-го аргумента ($N для PG, ? для SQLite).
func (s *DBStore) ph(n int) string {
	if s.kind == config.DBSQLite {
		return "?"
	}
	return fmt.Sprintf("$%d", n)
}
