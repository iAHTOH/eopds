// Package web обслуживает библиотеку, OPDS, административную панель и мастер установки.
package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	selfupdater "github.com/iAHTOH/go-selfupdater"

	"github.com/iAHTOH/eopds/internal/comms/emailcheck"
	"github.com/iAHTOH/eopds/internal/comms/telegram"
	"github.com/iAHTOH/eopds/internal/comms/whatsapp"
	"github.com/iAHTOH/eopds/internal/help"
	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/platform/i18n"
	"github.com/iAHTOH/eopds/internal/platform/version"
	"github.com/iAHTOH/eopds/internal/store"
)

// instanceID — уникальный идентификатор текущего процесса (генерируется при
// старте). Страница «Обновления» ждёт его смены после пересоздания
// контейнера: commit и версия могут совпасть (перезапуск того же образа),
// а instanceID меняется при каждом запуске.
var instanceID = newInstanceID()

// newInstanceID — случайный 8-байтовый идентификатор в hex.
func newInstanceID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}

type Server struct {
	cfg config.Config
	log *slog.Logger
	// bootAt — время запуска процесса: от него считается расписание
	// резервного копирования, пока не было ни одного прогона.
	bootAt       time.Time
	mu           sync.RWMutex
	store        store.Store // nil, пока не установлено/не подключено
	demoRequests sync.RWMutex

	// Наборы шаблонов: каждая страница = layout + страница (изолированно).
	pages map[string]*template.Template
	i18n  *i18n.Bundle

	newTelegramClient   func(string) telegramAPI
	telegramConfigured  bool            // защищено mu
	telegramUsername    string          // защищено mu
	telegramDelivery    telegramAPI     // защищено mu
	telegramDeliveryCtx context.Context // защищено mu
	telegramMu          sync.Mutex
	telegramCtx         context.Context // защищено telegramMu
	stopTelegram        func()          // защищено telegramMu
	whatsapp            whatsappBot

	scan   *scanState   // состояние единственного фонового сканирования
	clear  *clearState  // состояние фоновой очистки библиотеки
	backup *backupState // состояние фоновых операций резервного копирования

	// logs — текущие настройки журнала (уровень и журнал запросов).
	// Меняются из «Настройки → Журнал» на лету, без перезапуска.
	logs *logState

	// autoUpdate — автообновление (Настройки → Обновления): настройка и
	// версия, на которой попытка уже падала. Заполняется при старте из БД
	// (LoadUpdateSettings), меняется из веба на лету.
	autoUpdate *autoUpdateState

	// mail — отправка исходящих писем (SMTP).
	mail *mailService
	// mailCheck — проверка адресов (синтаксис + MX) с кэшем.
	mailCheck *emailcheck.Checker

	// Ограничители публичных форм (сброс пароля): по адресу и по IP.
	resetByEmail *rateLimiter
	resetByIP    *rateLimiter

	// updater — самообновление (проверка релизов на GitHub и подмена
	// бинарника). nil, если отключено конфигурацией или окружение
	// не позволяет определить путь к исполняемому файлу.
	updater *selfupdater.Updater

	// Руководство (/help): встроенные markdown-документы docs.
	helpOnce sync.Once
	helpBook *help.Book
	// stopMaintenance — остановка фонового обслуживания БД (выставляется
	// в StartMaintenance); нужна для корректного завершения перед
	// перезапуском после самообновления.
	stopMaintenance func()

	// otaMu — мьютекс состоявшейся Docker-операции обновления (Docker OTA).
	// Держится с момента запуска helper-контейнера до его завершения, чтобы
	// повторный запрос не запустил вторую операцию (см. update_docker.go).
	otaMu sync.Mutex

	// Серверный синтез речи в читалке: семафор одновременных запросов
	// к серверу синтеза и его предел (0 — по умолчанию, см. reader_tts.go).
	ttsSemOnce     sync.Once
	ttsSem         chan struct{}
	ttsMaxParallel int

	// Кеш списка голосов сервера синтеза: адрес -> голоса и время чтения.
	speechVoices speechVoiceCache

	// appCtx — общий контекст жизненного цикла фоновых задач, отменяемый
	// при остановке процесса. Защищён mu.
	appCtx context.Context
	// bgMu/bgWG учитывают все фоновые goroutine, чтобы при остановке
	// дождаться их завершения до закрытия БД.
	bgMu      sync.Mutex
	bgWG      sync.WaitGroup
	bgClosing bool
}

// New создаёт сервер и строит наборы шаблонов.
func New(cfg config.Config, log *slog.Logger) (*Server, error) {
	if cfg.DemoMode {
		base, err := normalizePublicURL(cfg.DemoBaseURL)
		if err != nil {
			return nil, fmt.Errorf("EOPDS_DEMO_BASE_URL: %w", err)
		}
		cfg.DemoBaseURL = base
	}
	bundle, err := i18n.Load()
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, log: log, bootAt: time.Now(), pages: make(map[string]*template.Template), i18n: bundle,
		scan: newScanState(), clear: newClearState(), backup: newBackupState(), mailCheck: emailcheck.NewChecker(),
		logs:         newLogState(cfg),
		autoUpdate:   newAutoUpdateState(),
		resetByEmail: newRateLimiter(resetPerEmailLimit, resetPerEmailWindow),
		resetByIP:    newRateLimiter(resetPerIPLimit, resetPerIPWindow)}
	s.mail = newMailService(s)
	s.newTelegramClient = func(token string) telegramAPI { return telegram.New(token) }
	s.whatsapp = whatsapp.New(cfg.ConfigDir, log, s.handleWhatsAppMessage)
	// Самообновление: апдейтер создаётся сразу (статус нужен разделу
	// «Обновления»), фоновая проверка стартует из main через StartUpdater.
	s.initUpdater()
	pageFiles := map[string]string{
		"install":         "templates/install.html",
		"home":            "templates/home.html",
		"library":         "templates/library.html",
		"library_catalog": "templates/library_catalog.html",
		"library_books":   "templates/library_books.html",
		"library_authors": "templates/library_authors.html",
		"library_series":  "templates/library_series.html",
		"library_genres":  "templates/library_genres.html",
		"library_book":    "templates/library_book.html",
		"reader":          "templates/reader.html",
		"settings":        "templates/settings.html",
		"profile":         "templates/profile.html",
		"login":           "templates/login.html",
		"reset":           "templates/reset.html",
		"reset_confirm":   "templates/reset_confirm.html",
		"verify":          "templates/verify.html",
		"invite":          "templates/invite.html",
		"library_home":    "templates/library_home.html",
		"messages":        "templates/messages.html",
		"message_thread":  "templates/message_thread.html",
		"help":            "templates/help.html",
		"help_page":       "templates/help_page.html",
	}
	for name, file := range pageFiles {
		for _, lang := range bundle.Languages() {
			base := template.New("layout").Funcs(template.FuncMap{
				"T": bundle.Translator(lang), "langName": langName, "langCode": langCode,
				"roleName": roleName, "kb": kb, "trim": trimText, "initial": greetingInitial,
				"div2": div2, "seq": seq, "mul2": mul2, "splitParas": splitParas,
				"printfMsg": printfMsgAny, "csrfField": templateCSRFField, "csrfToken": templateCSRFToken,
				"assetVersion": assetVersion, "plural": plural(bundle.Translator(lang), lang),
			})
			if _, err := base.ParseFS(templatesFS, "templates/layout.html", "templates/chrome.html", "templates/lib_parts.html", "templates/library_entities.html", "templates/settings_parts.html", file); err != nil {
				return nil, err
			}
			s.pages[name+"/"+lang] = base
		}
	}
	return s, nil
}

// SetStore устанавливает активное хранилище (после подключения/установки).
func (s *Server) SetStore(st store.Store) {
	s.mu.Lock()
	s.store = st
	s.mu.Unlock()
}

func (s *Server) getStore() store.Store {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.store
}

// SetAppContext задаёт общий контекст жизненного цикла фоновых задач.
// Должен вызываться один раз при старте процесса (до запуска воркеров).
func (s *Server) SetAppContext(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	s.appCtx = ctx
	s.mu.Unlock()
}

// appContext возвращает общий контекст жизненного цикла. Если он не задан
// (например, в юнит-тестах), используется context.Background().
func (s *Server) appContext() context.Context {
	s.mu.RLock()
	ctx := s.appCtx
	s.mu.RUnlock()
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// GoBackground запускает фоновую задачу под учётом Server. Возвращает false,
// если сервер уже остановился и новые фоновые задачи не принимаются.
func (s *Server) GoBackground(fn func()) bool {
	s.bgMu.Lock()
	if s.bgClosing {
		s.bgMu.Unlock()
		return false
	}
	s.bgWG.Add(1)
	s.bgMu.Unlock()
	go func() {
		defer s.bgWG.Done()
		fn()
	}()
	return true
}

// backgroundClosing сообщает, что приём новых фоновых задач закрыт.
func (s *Server) backgroundClosing() bool {
	s.bgMu.Lock()
	defer s.bgMu.Unlock()
	return s.bgClosing
}

// WaitBackground закрывает приём новых фоновых задач и ждёт завершения уже
// запущенных. Если ctx отменён раньше, возвращает его ошибку (ожидание можно
// продолжить повторным вызовом).
func (s *Server) WaitBackground(ctx context.Context) error {
	s.bgMu.Lock()
	s.bgClosing = true
	s.bgMu.Unlock()
	done := make(chan struct{})
	go func() {
		s.bgWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.handlePortal)
	mux.HandleFunc("GET /install", s.handleInstallForm)
	mux.HandleFunc("POST /install", s.handleInstallSubmit)
	mux.HandleFunc("GET /login", s.handleLoginForm)
	mux.HandleFunc("POST /login", s.publicForm(s.handleLoginSubmit))
	mux.HandleFunc("POST /logout", s.requireAuth(s.handleLogout))
	mux.HandleFunc("GET /reset", s.handleResetForm)
	mux.HandleFunc("POST /reset", s.publicForm(s.handleResetSubmit))
	mux.HandleFunc("GET /reset/confirm", s.handleResetConfirm)
	mux.HandleFunc("POST /reset/confirm", s.publicForm(s.handleResetConfirm))
	// Ссылку подтверждения можно открыть без сессии, в том числе на другом устройстве.
	mux.HandleFunc("GET /verify", s.handleVerifyConfirm)
	mux.HandleFunc("GET /invite", s.handleInvite)
	mux.HandleFunc("POST /invite", s.publicForm(s.handleInvite))
	mux.HandleFunc("GET /dashboard", s.requireAuth(s.handleDashboard))
	mux.HandleFunc("GET /dashboard/popular", s.requireAuth(s.handleDashboardPopular))
	mux.HandleFunc("GET /dashboard/events/download", s.requireAuth(s.handleEventsDownload))
	// Гостям доступны каталог и карточки. Выдача файлов проверяет сессию.
	mux.HandleFunc("GET /library", s.optionalAuth(s.handleLibraryIndex))
	mux.HandleFunc("GET /library/books", s.optionalAuth(s.handleLibraryBooks))
	mux.HandleFunc("GET /library/catalog/{id}", s.optionalAuth(s.handleLibraryCatalog))
	mux.HandleFunc("GET /library/authors", s.optionalAuth(s.handleLibraryAuthors))
	mux.HandleFunc("GET /library/series", s.optionalAuth(s.handleLibrarySeries))
	mux.HandleFunc("GET /library/genres", s.optionalAuth(s.handleLibraryGenres))
	mux.HandleFunc("GET /library/book/{id}", s.optionalAuth(s.handleLibraryBook))
	mux.HandleFunc("GET /library/book/{id}/cover", s.optionalAuth(s.handleBookCover))
	mux.HandleFunc("GET /library/search", s.optionalAuth(s.handleLibrarySearch))
	mux.HandleFunc("GET /library/suggest", s.optionalAuth(s.handleLibrarySuggest))
	mux.HandleFunc("GET /library/new", s.optionalAuth(s.handleLibraryNew))
	mux.HandleFunc("GET /library/book/{id}/download", s.requireAuth(s.handleBookDownload))
	mux.HandleFunc("GET /library/book/{id}/read", s.requireAuth(s.handleBookRead))
	mux.HandleFunc("GET /library/book/{id}/html", s.requireAuth(s.handleBookHTML))
	mux.HandleFunc("GET /library/book/{id}/reader/source", s.requireAuth(s.handleReaderSource))
	mux.HandleFunc("GET /library/book/{id}/reader/pages", s.requireAuth(s.handleDjVuPages))
	mux.HandleFunc("GET /library/book/{id}/reader/page/{page}", s.requireAuth(s.handleDjVuPage))
	// Серверный синтез речи: фрагмент книги и список голосов для плеера.
	mux.HandleFunc("POST /reader/tts", s.requireAuth(s.handleReaderTTS))
	mux.HandleFunc("GET /reader/tts/voices", s.requireAuth(s.handleReaderTTSVoices))
	mux.HandleFunc("POST /library/book/{id}/progress", s.requireAuth(s.handleBookProgress))
	mux.HandleFunc("GET /library/book/{id}/toc", s.requireAuth(s.handleBookTOC))
	mux.HandleFunc("GET /library/book/{id}/bookmarks", s.requireAuth(s.handleBookBookmarksList))
	mux.HandleFunc("POST /library/book/{id}/bookmarks", s.requireAuth(s.handleBookBookmarkAdd))
	mux.HandleFunc("POST /library/book/{id}/bookmarks/{bid}/delete", s.requireAuth(s.handleBookBookmarkDelete))
	mux.HandleFunc("POST /library/book/{id}/shelf", s.requireAuth(s.handleBookShelfAdd))
	mux.HandleFunc("POST /library/book/{id}/rate", s.requireAuth(s.handleBookRate))
	mux.HandleFunc("POST /library/book/{id}/comment", s.requireAuth(s.handleBookCommentAdd))
	mux.HandleFunc("POST /library/book/{id}/comment/{cid}/delete", s.requireAuth(s.handleBookCommentDelete))

	// OPDS запрашивает HTTP Basic через ответ 401 с WWW-Authenticate.
	mux.HandleFunc("GET /opds", s.requireAuthOPDS(s.handleOPDSRoot))
	mux.HandleFunc("GET /opds/catalogs", s.requireAuthOPDS(s.handleOPDSCatalogs))
	mux.HandleFunc("GET /opds/catalog/{id}", s.requireAuthOPDS(s.handleOPDSCatalog))
	mux.HandleFunc("GET /opds/catalog/{id}/books", s.requireAuthOPDS(s.handleOPDSCatalogBooks))
	mux.HandleFunc("GET /opds/new", s.requireAuthOPDS(s.handleOPDSNew))
	mux.HandleFunc("GET /opds/books", s.requireAuthOPDS(s.handleOPDSBooks))
	mux.HandleFunc("GET /opds/search", s.requireAuthOPDS(s.handleOPDSSearch))
	mux.HandleFunc("GET /opds/search.xml", s.requireAuthOPDS(s.handleOPDSSearchDescription))
	mux.HandleFunc("GET /opds/authors", s.requireAuthOPDS(s.handleOPDSAuthors))
	mux.HandleFunc("GET /opds/series", s.requireAuthOPDS(s.handleOPDSSeries))
	mux.HandleFunc("GET /opds/genres", s.requireAuthOPDS(s.handleOPDSGenres))
	mux.HandleFunc("GET /library/shelf", s.requireAuth(s.handleLibraryShelf))
	mux.HandleFunc("GET /messages", s.requireAuth(s.handleMessagesList))
	mux.HandleFunc("POST /messages/new", s.requireAuth(s.handleMessageNew))
	mux.HandleFunc("GET /messages/{id}", s.requireAuth(s.handleMessageThread))
	mux.HandleFunc("GET /messages/{id}/poll", s.requireAuth(s.handleMessagePoll))
	mux.HandleFunc("POST /messages/{id}/send", s.requireAuth(s.handleMessageSend))
	mux.HandleFunc("POST /messages/{id}/read", s.requireAuth(s.handleMessageRead))
	mux.HandleFunc("POST /messages/{id}/hide", s.requireAuth(s.handleMessageHide))
	mux.HandleFunc("POST /messages/{id}/mute", s.requireAuth(s.handleMessageMute))
	mux.HandleFunc("POST /library/shelf/{id}/remove", s.requireAuth(s.handleShelfRemove))
	mux.HandleFunc("POST /scan/run", s.requireAuth(s.requireRole("admin", s.handleScanRun)))
	mux.HandleFunc("GET /scan/status", s.requireAuth(s.handleScanStatus))
	mux.HandleFunc("GET /settings/clear-status", s.requireAuth(s.requireRole("admin", s.handleClearStatus)))
	mux.HandleFunc("GET /settings/cache-size", s.requireAuth(s.requireRole("admin", s.handleCacheSize)))
	mux.HandleFunc("POST /scan/cancel", s.requireAuth(s.requireRole("admin", s.handleScanCancel)))
	mux.HandleFunc("GET /settings", s.requireAuth(s.requireMinRole("moderator", s.handleSection("settings"))))
	mux.HandleFunc("POST /settings/scan-dirs", s.requireAuth(s.requireRole("admin", s.handleSaveScanPaths)))
	mux.HandleFunc("POST /settings/scan/schedule", s.requireAuth(s.requireRole("admin", s.handleSaveScanSchedule)))
	mux.HandleFunc("POST /settings/clear-library", s.requireAuth(s.requireRole("admin", s.handleClearLibrary)))
	mux.HandleFunc("POST /settings/clear-cache", s.requireAuth(s.requireRole("admin", s.handleClearCache)))
	mux.HandleFunc("POST /settings/mail", s.requireAuth(s.requireRole("admin", s.handleSaveMail)))
	mux.HandleFunc("POST /settings/mail/verify", s.requireAuth(s.requireRole("admin", s.handleVerifyMail)))
	mux.HandleFunc("POST /settings/mail/test", s.requireAuth(s.requireRole("admin", s.handleTestMail)))
	mux.HandleFunc("POST /settings/mail/clear", s.requireAuth(s.requireRole("admin", s.handleClearMailLog)))
	mux.HandleFunc("POST /settings/telegram", s.requireChatAuth(s.requireRole("admin", s.handleSaveTelegram)))
	mux.HandleFunc("POST /settings/telegram/test", s.requireChatAuth(s.requireRole("admin", s.handleTestTelegram)))
	mux.HandleFunc("GET /settings/whatsapp/status", s.requireAuth(s.requireRole("admin", s.handleWhatsAppStatus)))
	mux.HandleFunc("GET /settings/whatsapp/qr", s.requireAuth(s.requireRole("admin", s.handleWhatsAppQR)))
	mux.HandleFunc("POST /settings/whatsapp", s.requireChatAuth(s.requireRole("admin", s.handleWhatsAppSetup)))
	mux.HandleFunc("POST /settings/genres", s.requireAuth(s.requireMinRole("moderator", s.handleSaveGenre)))
	mux.HandleFunc("POST /library/book/{id}/genres", s.requireAuth(s.requireMinRole("moderator", s.handleSaveBookGenres)))
	mux.HandleFunc("POST /settings/general/base-url", s.requireAuth(s.requireRole("admin", s.handleSaveBaseURL)))
	mux.HandleFunc("POST /settings/general", s.requireAuth(s.requireRole("admin", s.handleBrandingAbout)))
	mux.HandleFunc("POST /settings/log", s.requireAuth(s.requireRole("admin", s.handleSaveLogSettings)))
	mux.HandleFunc("POST /settings/speech", s.requireAuth(s.requireRole("admin", s.handleSaveSpeech)))
	mux.HandleFunc("POST /settings/speech/check", s.requireAuth(s.requireRole("admin", s.handleSpeechCheck)))
	mux.HandleFunc("POST /settings/speech/test", s.requireAuth(s.requireRole("admin", s.handleSpeechTest)))
	mux.HandleFunc("POST /settings/general/logo", s.requireAuth(s.requireRole("admin", s.handleBrandingLogo)))
	mux.HandleFunc("POST /settings/general/hero", s.requireAuth(s.requireRole("admin", s.handleBrandingHero)))
	mux.HandleFunc("GET /branding/logo", s.handleBrandingLogoServe)
	mux.HandleFunc("GET /branding/hero", s.handleBrandingHeroServe)
	mux.HandleFunc("GET /settings/update", s.requireAuth(s.requireRole("admin", s.handleUpdatePage)))
	mux.HandleFunc("POST /settings/update/check", s.requireAuth(s.requireRole("admin", s.handleUpdatePageCheck)))
	mux.HandleFunc("POST /settings/update/apply", s.requireAuth(s.requireRole("admin", s.handleUpdatePageApply)))
	mux.HandleFunc("POST /settings/update/auto", s.requireAuth(s.requireRole("admin", s.handleSaveAutoUpdate)))
	// Резервное копирование пользовательских данных: настройки, копия,
	// проверка, восстановление.
	mux.HandleFunc("POST /settings/backup/save", s.requireAuth(s.requireRole("admin", s.handleSaveBackupSettings)))
	mux.HandleFunc("POST /settings/backup/run", s.requireAuth(s.requireRole("admin", s.handleBackupRun)))
	mux.HandleFunc("POST /settings/backup/verify", s.requireAuth(s.requireRole("admin", s.handleBackupVerify)))
	mux.HandleFunc("POST /settings/backup/restore", s.requireAuth(s.requireRole("admin", s.handleBackupRestore)))
	mux.HandleFunc("POST /settings/backup/delete", s.requireAuth(s.requireRole("admin", s.handleBackupDelete)))
	mux.HandleFunc("GET /settings/backup/status", s.requireAuth(s.requireRole("admin", s.handleBackupStatus)))
	mux.HandleFunc("GET /settings/backup/download", s.requireAuth(s.requireRole("admin", s.handleBackupDownload)))
	// Скачивание выбранных копий формой: одна копия уходит своим файлом,
	// несколько — одним zip-архивом.
	mux.HandleFunc("POST /settings/backup/download", s.requireAuth(s.requireRole("admin", s.handleBackupDownload)))
	// Обработчики дополнительно проверяют, может ли актор управлять целевым пользователем.
	mux.HandleFunc("GET /settings/users/{id}/stats", s.requireAuth(s.requireMinRole("moderator", s.handleUserStats)))
	mux.HandleFunc("POST /settings/users/create", s.requireAuth(s.requireMinRole("moderator", s.handleUserCreate)))
	mux.HandleFunc("POST /settings/users/{id}/role", s.requireAuth(s.requireRole("admin", s.handleUserRole)))
	mux.HandleFunc("POST /settings/users/{id}/active", s.requireAuth(s.requireMinRole("moderator", s.handleUserActive)))
	mux.HandleFunc("POST /settings/users/{id}/password", s.requireAuth(s.requireMinRole("moderator", s.handleUserPassword)))
	mux.HandleFunc("POST /settings/users/{id}/delete", s.requireAuth(s.requireRole("admin", s.handleUserDelete)))
	// Приглашения: модератор и выше (роль ограничивается в обработчике).
	mux.HandleFunc("POST /settings/users/invite", s.requireAuth(s.requireMinRole("moderator", s.handleUserInvite)))
	mux.HandleFunc("GET /settings/profile", s.requireAuth(s.handleProfile))
	mux.HandleFunc("POST /settings/profile/opds", s.requireAuth(s.handleProfileOPDS))
	mux.HandleFunc("POST /settings/profile", s.requireAuth(s.handleProfileSave))
	mux.HandleFunc("POST /settings/profile/password", s.requireAuth(s.handlePasswordChange))
	mux.HandleFunc("POST /settings/profile/avatar", s.requireAuth(s.handleAvatarUpload))
	mux.HandleFunc("POST /settings/profile/logout-others", s.requireAuth(s.handleLogoutOthers))
	mux.HandleFunc("POST /settings/profile/telegram/link", s.requireChatAuth(s.handleTelegramLink))
	mux.HandleFunc("POST /settings/profile/telegram/unlink", s.requireChatAuth(s.handleTelegramUnlink))
	mux.HandleFunc("POST /settings/profile/telegram/notifications", s.requireChatAuth(s.handleTelegramNotifications))
	mux.HandleFunc("POST /settings/profile/whatsapp/link", s.requireChatAuth(s.handleWhatsAppLink))
	mux.HandleFunc("POST /settings/profile/whatsapp/unlink", s.requireChatAuth(s.handleWhatsAppUnlink))
	mux.HandleFunc("POST /settings/profile/whatsapp/notifications", s.requireChatAuth(s.handleWhatsAppNotifications))
	mux.HandleFunc("POST /settings/profile/verify", s.requireAuth(s.handleResendVerification))
	mux.HandleFunc("POST /settings/profile/verify/code", s.requireAuth(s.handleVerifyCode))
	mux.HandleFunc("GET /settings/avatar", s.requireAuth(s.handleAvatarServe))
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /api/admin/update",
		s.requireAuth(s.requireRole("admin", s.handleUpdateStatus)))
	mux.HandleFunc("POST /api/admin/update/check",
		s.requireAuth(s.requireRole("admin", s.handleUpdateCheck)))
	mux.HandleFunc("POST /api/admin/update/apply",
		s.requireAuth(s.requireRole("admin", s.handleUpdateApply)))
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/version", s.handleVersion)
	mux.HandleFunc("GET /static/", serveStatic)
	// Руководство пользователя: те же markdown-документы, что в docs/
	// репозитория. Публично, как /library, и так же разбирает сессию:
	// иначе у вошедшего в шапке пропадают аватарка и меню профиля.
	mux.HandleFunc("GET /help", s.optionalAuth(s.handleHelpIndex))
	mux.HandleFunc("GET /help/cover/{path...}", s.handleHelpCover)
	mux.HandleFunc("GET /help/img/{path...}", s.handleHelpImg)
	mux.HandleFunc("GET /help/{path...}", s.optionalAuth(s.handleHelpPage))
	mux.HandleFunc("GET /doc", s.handleHelpDoc)
	return s.withSecurityHeaders(s.sameOriginGuard(s.demoGuard(mux, s.withAccessLog(s.withThemeCookie(mux)))))
}

// slowHTTPThreshold — порог, после которого запрос попадает в журнал даже
// при выключенном EOPDS_LOG_HTTP: медленный запрос — повод разобраться.
const slowHTTPThreshold = 2 * time.Second

// withAccessLog — необязательный журнал HTTP-запросов.
//
// Построчная запись на каждый запрос включается только флагом
// EOPDS_LOG_HTTP=true (или "log": {"http": true} в config.json). По
// умолчанию журнала запросов нет: на активной библиотеке он пишет тысячи
// строк в час, занимает место и тратит CPU. Но ошибки сервера и медленные
// запросы (> slowHTTPThreshold) пишутся всегда — это редкие события, и
// именно они нужны при разборе проблем.
//
// Статика (/static/) без флага не журналируется вовсе: это самая частая
// группа запросов и наименее информативная.
func (s *Server) withAccessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		elapsed := time.Since(start)

		// Ошибки сервера пишем всегда: это редко и важно.
		if rec.status >= http.StatusInternalServerError {
			s.log.Error("http: ошибка сервера",
				"method", r.Method, "path", r.URL.Path,
				"status", rec.status, "elapsed", elapsed.String(), "remote", clientIP(r))
			return
		}
		// Медленный запрос — тоже всегда.
		if elapsed > slowHTTPThreshold {
			s.log.Warn("http: медленный запрос",
				"method", r.Method, "path", r.URL.Path,
				"status", rec.status, "elapsed", elapsed.String())
			return
		}
		if !s.logHTTPEnabled() {
			return
		}
		if strings.HasPrefix(r.URL.Path, "/static/") {
			return
		}
		// Уровень debug: при EOPDS_LOG_LEVEL=info строки не пишутся даже с
		// включённым флагом — чтобы флаг HTTP не перебивал общий уровень.
		if !s.log.Enabled(context.Background(), slog.LevelDebug) {
			return
		}
		s.log.Debug("http: запрос",
			"method", r.Method, "path", r.URL.Path, "query", r.URL.RawQuery,
			"status", rec.status, "elapsed", elapsed.String(), "remote", clientIP(r))
	})
}

// statusRecorder и его методы объявлены в update.go (там он измеряет код
// ответа для журнала событий). Здесь используем тот же тип, чтобы не
// дублировать обёртку ResponseWriter.

// httpStatusRecorder — обёртка над statusRecorder из update.go, которая
// дополнительно помнит,
// если заголовок ответа не отправлялся явно: тогда в журнале будет 200.
// Unwrap нужен, чтобы http.ResponseController (и Flusher через него) видел
// исходный ResponseWriter — иначе ломается потоковая отдача файлов.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (s *Server) withThemeCookie(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if t := r.URL.Query().Get("theme"); isKnownTheme(t) {
			http.SetCookie(w, &http.Cookie{
				Name: "theme", Value: t, Path: "/", MaxAge: 31536000,
				SameSite: http.SameSiteLaxMode,
			})
		}
		if l := r.URL.Query().Get("lang"); s.i18n.Has(l) {
			http.SetCookie(w, &http.Cookie{
				Name: "lang", Value: l, Path: "/", MaxAge: 31536000,
				SameSite: http.SameSiteLaxMode,
			})
		}
		// Числовой языковой фильтр (?lang=0|1|2|3|9) запоминаем отдельно,
		// чтобы он сохранялся при переходах по ссылкам без ?lang=.
		if lv := r.URL.Query().Get("lang"); lv != "" {
			if n, err := strconv.Atoi(lv); err == nil {
				switch n {
				case 0, 1, 2, 3, 9:
					http.SetCookie(w, &http.Cookie{
						Name: "lang_num", Value: lv, Path: "/", MaxAge: 31536000,
						SameSite: http.SameSiteLaxMode,
					})
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) isInstalled(ctx context.Context) bool {
	st := s.getStore()
	if st == nil {
		return false
	}
	ok, err := st.IsInstalled(ctx)
	if err != nil {
		s.log.Warn("проверка установки", "err", err)
		return false
	}
	return ok
}

func templateCSRFToken(data any) string {
	values, _ := data.(map[string]any)
	token, _ := values["CSRFToken"].(string)
	return token
}

func templateCSRFField(data any) template.HTML {
	return template.HTML(`<input type="hidden" name="` + csrfFormField + `" value="` + template.HTMLEscapeString(templateCSRFToken(data)) + `">`)
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, page string, data map[string]any) {
	lang := resolveLang(r)
	if !s.i18n.Has(lang) {
		lang = i18n.DefaultLang
	}
	tmpl, ok := s.pages[page+"/"+lang]
	if !ok {
		s.log.Error("render: unknown page", "page", page)
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	token := csrfToken(r)
	if token == "" {
		token = s.setCSRFCookie(w, r)
	}
	data["CSRFToken"] = token
	// Номер для инлайновых скриптов страницы: тот же, что в заголовке
	// Content-Security-Policy (см. security.go).
	data["CSPNonce"] = cspNonce(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := tmpl.ExecuteTemplate(w, "layout", data); err != nil {
		s.log.Error("render", "page", page, "err", err)
		http.Error(w, "template error", http.StatusInternalServerError)
	}
}

func (s *Server) baseData(r *http.Request) map[string]any {
	var user *store.User
	if u := currentUser(r); u != nil {
		user = u
	}
	data := map[string]any{
		"User":     user,
		"IsAdmin":  user != nil && (user.IsRoot || user.Role == "admin"),
		"Version":  version.String(),
		"DemoMode": s.cfg.DemoMode,
		"Theme":    resolveThemeFor(r, user),
		"Lang":     resolveLangFor(r, user),
		"Langs":    s.i18n.Languages(),
		"Nav":      "",
	}
	// Бейдж непрочитанных ЛС в шапке: считаем на каждой странице (короткий
	// запрос по индексу). Число > 99 показываем как «99+».
	if user != nil {
		if st := s.getStore(); st != nil {
			if n, err := st.DMUnreadCount(r.Context(), user.ID); err == nil && n > 0 {
				if n > 99 {
					data["DMUnreadBadge"] = "99+"
				} else {
					data["DMUnreadBadge"] = strconv.FormatInt(n, 10)
				}
			}
		}
	}
	// Брендирование (название, логотип, картинка главной) — часть каркаса,
	// поэтому подставляется на каждой странице.
	s.applyBranding(r, data)
	// Общие данные шапки и футера.
	if st := s.getStore(); st != nil {
		if rb, err := st.RandomBook(r.Context()); err == nil {
			data["RandomBook"] = rb
		}
		// Новые поступления (последние добавленные в библиотеку книги).
		if nb, err := st.RecentBooks(r.Context(), 3); err == nil {
			data["NewBooks"] = nb
		}
		// Книжная полка пользователя (последние добавленные на полку).
		if user != nil {
			if books, err := st.ShelfPreview(r.Context(), user.ID); err == nil {
				data["ShelfBooks"] = books
			}
		}
		// Каталоги верхнего уровня — для выпадающего меню «Каталоги» в шапке.
		// Хранилище обновляет кэш после сканирования.
		if cats, err := st.ListRootCatalogs(r.Context()); err == nil {
			data["RootCatalogs"] = cats
		}
	}
	return data
}

func (s *Server) handlePortal(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if !s.isInstalled(r.Context()) {
		http.Redirect(w, r, "/install", http.StatusSeeOther)
		return
	}
	if _, r2 := s.authenticate(w, r); r2 != nil {
		r = r2
	}
	data := s.libData(r, "")
	data["Nav"] = ""
	data["Portal"] = true
	if u := currentUser(r); u != nil {
		if st := s.getStore(); st != nil {
			if books, err := st.ContinueReading(r.Context(), u.ID, 4); err == nil {
				data["ContinueBooks"] = books
			}
		}
	}
	s.render(w, r, "library_home", data)
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	data := s.baseData(r)
	data["Installed"] = true
	data["Nav"] = "dashboard"
	ctx := r.Context()
	if st := s.getStore(); st != nil {
		if stats, err := st.Stats(ctx); err != nil {
			s.log.Warn("dashboard: stats", "err", err)
		} else {
			data["Stats"] = stats
		}
		if pg, err := st.PopularBooks(ctx, store.PopularByDownloads, 1, 3, false); err == nil {
			data["PopularDownloads"] = pg.Items
		}
		if pg, err := st.PopularBooks(ctx, store.PopularByRating, 1, 3, false); err == nil {
			data["PopularRating"] = pg.Items
		}
		if sum, ok := loadScanSummary(ctx, st); ok {
			data["LastScan"] = sum
			if t, err := time.Parse(time.RFC3339, sum.StartedAt); err == nil {
				data["LastScanStart"] = t.Local().Format("02.01.2006 15:04:05")
			}
			data["LastScanDur"] = formatDuration(time.Duration(sum.ElapsedMS) * time.Millisecond)
		}
	}
	s.render(w, r, "home", data)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	status := "ok"
	db := string(s.cfg.DBType)
	var schemaVersion int

	st := s.getStore()
	if st == nil {
		status = "no-db"
	} else if err := st.Ping(r.Context()); err != nil {
		status = "error"
	} else if v, err := st.SchemaVersion(r.Context()); err == nil {
		schemaVersion = v
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":         status,
		"version":        version.Version,
		"commit":         version.Commit,
		"built_at":       version.BuildTime,
		"instance":       instanceID,
		"schema_version": schemaVersion,
		"db":             db,
	})
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"version":  version.Version,
		"commit":   version.Commit,
		"built_at": version.BuildTime,
		"go":       goVersion(),
	})
}

// requireInstalled редиректит на /install, если система не установлена.
// Возвращает true, если запрос можно продолжать.
func (s *Server) requireInstalled(w http.ResponseWriter, r *http.Request) bool {
	if !s.isInstalled(r.Context()) {
		http.Redirect(w, r, "/install", http.StatusSeeOther)
		return false
	}
	return true
}

func (s *Server) handleSection(nav string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.requireInstalled(w, r) {
			return
		}
		data := s.baseData(r)
		data["Nav"] = nav
		if nav == "settings" {
			s.settingsData(r, data)
			switch data["Sec"] {
			case "general":
				data["BaseURL"] = s.configuredBaseURL(r.Context(), s.getStore())
				data["BaseURLNotice"] = takeFlash(w, r, "base-url", "ok")
				data["BaseURLError"] = takeFlash(w, r, "base-url", "err")
			case "updates":
				w.Header().Set("Cache-Control", "no-store")
			case "telegram":
				w.Header().Set("Cache-Control", "no-store")
				data["TelegramNotice"] = takeFlash(w, r, "telegram", "ok")
				data["TelegramError"] = takeFlash(w, r, "telegram", "err")
			case "genres":
				data["GenreNotice"] = takeFlash(w, r, "genres", "ok")
				data["GenreError"] = takeFlash(w, r, "genres", "err")
			case "whatsapp":
				w.Header().Set("Cache-Control", "no-store")
				data["WhatsAppError"] = takeFlash(w, r, "whatsapp", "err")
			}
		}
		s.render(w, r, nav, data)
	}
}

// writeJSON пишет JSON-ответ. Кэш запрещён: версия/состояние должны быть
// свежими (страница обновления опрашивает /api/health и ждёт смены процесса —
// закешированный ответ «застрял» бы на старом instance/version).
func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
