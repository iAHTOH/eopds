// Command eopds запускает веб-сервер и сканер библиотеки.
// Без рабочей БД сервер открывает мастер установки (см. docs/deploy/configuration.md).
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/platform/version"
	"github.com/iAHTOH/eopds/internal/service/contentkeys"
	"github.com/iAHTOH/eopds/internal/store"
	"github.com/iAHTOH/eopds/internal/web"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "eopds:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cmd := "serve"
	if len(args) > 0 {
		cmd = args[0]
	}

	switch cmd {
	case "version", "-v", "--version":
		fmt.Println(version.String())
		return nil
	case "serve", "admin":
		return serve()
	case "demo-seed":
		return refreshDemoSeed(args[1:])
	case "scan":
		return runScan(args[1:])
	case "backup":
		return runBackup(args[1:])
	case "docs-epub":
		return runDocsEPUB(args[1:])
	case "-h", "--help", "help":
		// Справку, о которой попросили, печатаем в stdout: её можно
		// перенаправить в файл или конвейер. Ошибка уйдёт в stderr.
		usage(os.Stdout)
		return nil
	default:
		usage(os.Stderr)
		return fmt.Errorf("неизвестная подкоманда %q", cmd)
	}
}

// usage печатает список команд в переданный поток.
func usage(w io.Writer) {
	fmt.Fprintln(w, `Использование: eopds <команда>

Команды:
  serve      HTTP-сервер (портал, OPDS, админка, установка)
  admin      синоним serve
  scan       сканер коллекции (--root DIR)
  backup     резервные копии пользовательских данных: run, list, verify, restore
  demo-seed  подготовить эталон SQLite для демостенда
  docs-epub  собрать документацию в один EPUB (для демостенда)
  version    показать версию
  help       этот список`)
}

func serve() error {
	// Конфиг читается ДО логгера: уровень журнала задаётся в config.json/ENV.
	// Ошибку конфигурации запомним и сообщим уже через настроенный логгер.
	cfg, cfgErr := config.Load()
	if cfg.DemoMode {
		if cfgErr != nil {
			return cfgErr
		}
		return serveDemo(cfg)
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slogLevel(cfg.LogLevel),
	}))
	if cfgErr != nil {
		// Ошибка конфигурации не фатальна: покажем установщик.
		log.Warn("конфигурация", "err", cfgErr)
	}
	if cfg.LogLevel == config.LogLevelDebug {
		log.Debug("включён подробный журнал", "level", cfg.LogLevel,
			"http_requests", cfg.LogHTTPRequests)
	}

	srv, err := web.New(cfg, log)
	if err != nil {
		return err
	}
	// Уровень журнала можно менять из «Настройки → Журнал». Пересоздаём
	// логгер на LevelVar сервера: смена применится сразу, без рестарта.
	log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: srv.SlogLevelVar(),
	}))

	// Единый контекст жизненного цикла фоновых задач: отменяется по
	// SIGINT/SIGTERM (и при любом завершении serve). Все воркеры и фоновые
	// операции получают его производные, а перед закрытием БД мы ждём их
	// завершения.
	appCtx, cancelApp := context.WithCancel(context.Background())
	defer cancelApp()
	srv.SetAppContext(appCtx)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	go func() {
		select {
		case <-sigCh:
			// После первого сигнала сбрасываем перехват: повторный SIGINT/
			// SIGTERM завершит процесс принудительно, если застрял shutdown.
			signal.Stop(sigCh)
			signal.Reset(syscall.SIGINT, syscall.SIGTERM)
			cancelApp()
		case <-appCtx.Done():
			signal.Stop(sigCh)
		}
	}()

	// Зависший активный статус OTA от предыдущего процесса не должен
	// блокировать новую операцию или показывать «идёт обновление».
	if err := web.ResetStaleOTAStatus(); err != nil {
		log.Warn("OTA: сброс статуса предыдущего запуска", "err", err)
	}

	// Пытаемся подключиться к БД (если сконфигурирована). Ошибка подключения
	// не фатальна: сервер поднимется и покажет мастер установки/ошибку.
	// Делаем несколько попыток — контейнер БД может стартовать параллельно.
	var st store.Store
	if config.Configured(cfg) {
		st, err = openWithRetry(appCtx, cfg, log, 15, 2*time.Second)
	}
	if st == nil && err != nil && appCtx.Err() != nil {
		log.Info("запуск остановлен до подключения БД")
		return nil
	}
	var closeOnce sync.Once
	closeStore := func() error {
		var closeErr error
		closeOnce.Do(func() {
			if st != nil {
				if err := st.Close(); err != nil {
					closeErr = err
					log.Warn("закрытие БД", "err", err)
				}
			}
		})
		return closeErr
	}
	// Страховочный порядок на случай раннего выхода: сначала отмена и
	// ожидание фоновых задач, только потом закрытие БД.
	defer func() {
		cancelApp()
		waitCtx, waitCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer waitCancel()
		_ = srv.WaitBackground(waitCtx)
		_ = closeStore()
	}()

	if st != nil {
		srv.SetStore(st)
		// Настройки журнала из БД («Настройки → Журнал») поверх ENV/конфига:
		// то, что выбрал администратор в вебе, переживает перезапуск.
		if err := srv.LoadLogSettings(appCtx); err != nil {
			log.Warn("настройки журнала", "err", err)
		}
		// Автообновление («Настройки → Обновления»): настройка и версия,
		// на которой попытка уже падала, — из БД, переживают пересоздание.
		if err := srv.LoadUpdateSettings(appCtx); err != nil {
			log.Warn("настройки автообновления", "err", err)
		}
		log.Info("БД подключена", "type", cfg.DBType, "version", version.String())
		// Применяем config.json (root-администратор, каталоги сканирования).
		if err := srv.ApplyConfigOnStart(appCtx); err != nil {
			log.Warn("применение конфигурации", "err", err)
		}
		installed, _ := st.IsInstalled(appCtx)
		if installed {
			st.StartPageCache()
			// Ключи содержимого книг (internal/media/contentkey) появились
			// позже самих книг: у старых записей и у книг из INPX-индекса
			// они пусты. Досчитываем в фоне, порциями, с паузой, чтобы не
			// занимать диск; цикл сам завершится, когда считать будет нечего.
			srv.GoBackground(func() {
				stats, err := contentkeys.Run(appCtx, st, contentkeys.Options{
					Batch:      100,
					Pause:      500 * time.Millisecond,
					StartDelay: 30 * time.Second,
				})
				if err != nil && !errors.Is(err, context.Canceled) {
					log.Warn("ключи содержимого", "err", err)
					return
				}
				if err == nil && stats.Processed > 0 {
					log.Info("ключи содержимого", "ключей", stats.Keyed,
						"дубликатов", stats.Duplicates, "без файла", stats.Missing, "ошибок", stats.Errors)
				}
			})
		}
		if !installed {
			log.Info("система не установлена — требуется мастер установки")
		}
	} else {
		log.Info("БД не подключена, откроется мастер установки", "reason", err)
	}
	// Апдейтер не зависит от БД: проверка релизов работает и до установки.
	if !srv.StartUpdater(appCtx) {
		log.Info("самообновление неактивно", "interval", cfg.UpdateCheckInterval.String())
	}
	// Расписания резервного копирования и сканирования библиотеки (разделы
	// «Настройки → Резервное копирование» и «Настройки → Сканирование»):
	// выражения cron, проверяются раз в минуту.
	srv.StartSchedules(appCtx)
	// Автоустановка обновлений (если включена в «Настройки → Обновления»):
	// работает в ночном окне, сеть без нужды не трогает.
	srv.StartAutoUpdate(appCtx)
	stopTelegram := srv.StartTelegram(appCtx)
	stopWhatsApp := srv.StartWhatsApp(appCtx)
	// При установке через веб-интерфейс БД появится уже после старта сервера.
	stopMaintenance := srv.StartMaintenance(appCtx)

	stopWorkers := func() {
		stopTelegram()
		stopWhatsApp()
		stopMaintenance()
	}
	waitBackground := func() error {
		return srv.WaitBackground(context.Background())
	}
	return runHTTP(appCtx, cancelApp, stopWorkers, waitBackground, closeStore, cfg, srv, log)
}

const (
	httpReadHeaderTimeout = 10 * time.Second
	// ReadTimeout ограничивает чтение запроса (заголовки и тело) в production.
	httpReadTimeout = 60 * time.Second
	// WriteTimeout должен позволять длительные скачивания книг/резервных
	// копий и конвертации, но не быть бесконечным.
	httpWriteTimeout   = 30 * time.Minute
	httpIdleTimeout    = 2 * time.Minute
	httpMaxHeaderBytes = 64 << 10
	// httpShutdownTimeout — бюджет остановки HTTP меньше стандартного Docker
	// stop grace (10 с), чтобы осталось время на воркеры и закрытие БД.
	httpShutdownTimeout = 7 * time.Second
)

func newHTTPServer(cfg config.Config, handler http.Handler) *http.Server {
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: httpReadHeaderTimeout,
		ReadTimeout:       httpReadTimeout,
		WriteTimeout:      httpWriteTimeout,
		IdleTimeout:       httpIdleTimeout,
		MaxHeaderBytes:    httpMaxHeaderBytes,
	}
	if cfg.DemoMode {
		srv.ReadTimeout = 20 * time.Second
		srv.WriteTimeout = 30 * time.Second
		srv.IdleTimeout = 30 * time.Second
		srv.MaxHeaderBytes = 16 << 10
	}
	return srv
}

type shutdownHooks struct {
	cancel         context.CancelFunc
	httpShutdown   func(context.Context) error
	httpClose      func() error
	stopWorkers    func()
	waitBackground func() error
	closeStore     func() error
}

// shutdownApp отменяет общий контекст, одновременно останавливает HTTP и
// фоновые воркеры, а закрывает БД только строго после их завершения.
func shutdownApp(hooks shutdownHooks, httpBudget time.Duration, log *slog.Logger) error {
	if hooks.cancel != nil {
		hooks.cancel()
	}
	var errs []error
	if httpBudget <= 0 {
		httpBudget = httpShutdownTimeout
	}

	httpCtx, cancelHTTP := context.WithTimeout(context.Background(), httpBudget)
	defer cancelHTTP()
	httpDone := make(chan error, 1)
	go func() {
		if hooks.httpShutdown == nil {
			httpDone <- nil
			return
		}
		httpDone <- hooks.httpShutdown(httpCtx)
	}()

	bgDone := make(chan error, 1)
	go func() {
		if hooks.stopWorkers != nil {
			hooks.stopWorkers()
		}
		if hooks.waitBackground != nil {
			bgDone <- hooks.waitBackground()
			return
		}
		bgDone <- nil
	}()

	if err := <-httpDone; err != nil {
		if hooks.httpClose != nil {
			if cerr := hooks.httpClose(); cerr != nil && !errors.Is(cerr, http.ErrServerClosed) {
				errs = append(errs, fmt.Errorf("HTTP close: %w", cerr))
			}
		}
		errs = append(errs, fmt.Errorf("HTTP shutdown: %w", err))
	}

	timer := time.NewTimer(httpBudget)
	defer timer.Stop()
	for {
		select {
		case err := <-bgDone:
			if err != nil {
				errs = append(errs, fmt.Errorf("ожидание фоновых задач: %w", err))
			}
			goto closeStore
		case <-timer.C:
			if log != nil {
				log.Warn("остановка: фоновые задачи всё ещё выполняются")
			}
			timer.Reset(httpBudget)
		}
	}

closeStore:
	if hooks.closeStore != nil {
		if err := hooks.closeStore(); err != nil {
			errs = append(errs, fmt.Errorf("закрытие БД: %w", err))
		}
	}
	return errors.Join(errs...)
}

func runHTTP(ctx context.Context, cancel context.CancelFunc, stopWorkers func(), waitBackground func() error, closeStore func() error, cfg config.Config, srv *web.Server, log *slog.Logger) error {
	httpSrv := newHTTPServer(cfg, srv.Handler())

	errCh := make(chan error, 1)
	go func() {
		log.Info("HTTP-сервер запущен", "addr", cfg.Addr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	var runErr error
	select {
	case err := <-errCh:
		runErr = err
	case <-ctx.Done():
		log.Info("остановка по сигналу")
	}
	shutdownErr := shutdownApp(shutdownHooks{
		cancel:       cancel,
		httpShutdown: httpSrv.Shutdown,
		httpClose:    httpSrv.Close,
		stopWorkers: func() {
			if stopWorkers != nil {
				stopWorkers()
			}
		},
		waitBackground: waitBackground,
		closeStore:     closeStore,
	}, httpShutdownTimeout, log)
	return errors.Join(runErr, shutdownErr)
}

// openWithRetry пытается открыть БД attempts раз с паузой delay между попытками.
// Нужен при параллельном старте контейнера БД (depends_on: healthy не гарантирует
// готовность при перезапуске). Возвращает последнюю ошибку, если не вышло.
func openWithRetry(ctx context.Context, cfg config.Config, log *slog.Logger, attempts int, delay time.Duration) (store.Store, error) {
	var err error
	for i := 1; i <= attempts; i++ {
		var st store.Store
		if st, err = store.Open(ctx, cfg, web.LoggerAdapter(log)); err == nil {
			return st, nil
		}
		if i < attempts {
			log.Info("БД ещё не готова, повтор подключения", "attempt", i, "of", attempts, "err", err)
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}
	return nil, err
}

// slogLevel переводит строковый уровень из конфига в slog.Level.
//
// Значение уже нормализовано config.NormalizeLogLevel (допустимы только
// error|warn|info|debug), поэтому неизвестное сюда не попадёт; на всякий
// случай неизвестное даёт info — журнал не должен ронять старт.
func slogLevel(level string) slog.Level {
	switch config.NormalizeLogLevel(level) {
	case config.LogLevelError:
		return slog.LevelError
	case config.LogLevelWarn:
		return slog.LevelWarn
	case config.LogLevelDebug:
		return slog.LevelDebug
	default:
		return slog.LevelInfo
	}
}
