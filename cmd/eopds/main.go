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

	// Пытаемся подключиться к БД (если сконфигурирована). Ошибка подключения
	// не фатальна: сервер поднимется и покажет мастер установки/ошибку.
	// Делаем несколько попыток — контейнер БД может стартовать параллельно.
	ctx := context.Background()
	var st store.Store
	if config.Configured(cfg) {
		st, err = openWithRetry(ctx, cfg, log, 15, 2*time.Second)
	}
	// Фоновая проверка обновлений: живёт до остановки процесса (ctxUpdate).
	ctxUpdate, cancelUpdate := context.WithCancel(context.Background())
	defer cancelUpdate()
	if st != nil {
		defer st.Close()
		srv.SetStore(st)
		// Настройки журнала из БД («Настройки → Журнал») поверх ENV/конфига:
		// то, что выбрал администратор в вебе, переживает перезапуск.
		if err := srv.LoadLogSettings(ctx); err != nil {
			log.Warn("настройки журнала", "err", err)
		}
		// Автообновление («Настройки → Обновления»): настройка и версия,
		// на которой попытка уже падала, — из БД, переживают пересоздание.
		if err := srv.LoadUpdateSettings(ctx); err != nil {
			log.Warn("настройки автообновления", "err", err)
		}
		log.Info("БД подключена", "type", cfg.DBType, "version", version.String())
		// Применяем config.json (root-администратор, каталоги сканирования).
		if err := srv.ApplyConfigOnStart(ctx); err != nil {
			log.Warn("применение конфигурации", "err", err)
		}
		installed, _ := st.IsInstalled(ctx)
		if installed {
			st.StartPageCache()
			// Ключи содержимого книг (internal/media/contentkey) появились
			// позже самих книг: у старых записей и у книг из INPX-индекса
			// они пусты. Досчитываем в фоне, порциями, с паузой, чтобы не
			// занимать диск; цикл сам завершится, когда считать будет нечего.
			go func() {
				stats, err := contentkeys.Run(ctxUpdate, st, contentkeys.Options{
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
			}()
		}
		if !installed {
			log.Info("система не установлена — требуется мастер установки")
		}
	} else {
		log.Info("БД не подключена, откроется мастер установки", "reason", err)
	}
	// Апдейтер не зависит от БД: проверка релизов работает и до установки.
	if !srv.StartUpdater(ctxUpdate) {
		log.Info("самообновление неактивно", "interval", cfg.UpdateCheckInterval.String())
	}
	// Расписания резервного копирования и сканирования библиотеки (разделы
	// «Настройки → Резервное копирование» и «Настройки → Сканирование»):
	// выражения cron, проверяются раз в минуту.
	srv.StartSchedules(ctxUpdate)
	// Автоустановка обновлений (если включена в «Настройки → Обновления»):
	// работает в ночном окне, сеть без нужды не трогает.
	srv.StartAutoUpdate(ctxUpdate)
	stopTelegram := srv.StartTelegram(ctxUpdate)
	defer stopTelegram()
	stopWhatsApp := srv.StartWhatsApp(ctxUpdate)
	defer stopWhatsApp()
	// При установке через веб-интерфейс БД появится уже после старта сервера.
	stopMaintenance := srv.StartMaintenance(ctxUpdate)
	defer stopMaintenance()

	return runHTTP(cfg, srv, log)
}

func runHTTP(cfg config.Config, srv *web.Server, log *slog.Logger) error {
	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	if cfg.DemoMode {
		httpSrv.ReadTimeout = 20 * time.Second
		httpSrv.WriteTimeout = 30 * time.Second
		httpSrv.IdleTimeout = 30 * time.Second
		httpSrv.MaxHeaderBytes = 16 << 10
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("HTTP-сервер запущен", "addr", cfg.Addr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	// Ожидание сигнала завершения или ошибки сервера.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)

	select {
	case err := <-errCh:
		return err
	case <-sig:
		log.Info("остановка по сигналу")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return httpSrv.Shutdown(shutdownCtx)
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
