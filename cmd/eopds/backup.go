package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/service/backup"
	"github.com/iAHTOH/eopds/internal/store"
)

// runBackup — резервное копирование из командной строки:
//
//	eopds backup run     --dir DIR [--password PW] [--full] [--volume-mb N]
//	eopds backup list    --dir DIR
//	eopds backup verify  --dir DIR [--password PW]
//	eopds backup restore --dir DIR [--password PW] [--metadata-only] [--root DIR]
//
// Те же операции доступны в интерфейсе («Настройки → Резервное копирование»),
// а CLI нужен там, где интерфейса нет: восстановление, проверка копии,
// ручной прогон на сервере.
func runBackup(args []string) error {
	cmd := "run"
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		backupUsage()
		return nil
	}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd = args[0]
		args = args[1:]
	}
	switch cmd {
	case "run":
		return backupRun(args)
	case "list":
		return backupList(args)
	case "verify":
		return backupVerify(args)
	case "restore":
		return backupRestore(args)
	case "-h", "--help", "help":
		backupUsage()
		return nil
	default:
		backupUsage()
		return fmt.Errorf("неизвестная команда резервного копирования %q", cmd)
	}
}

func backupUsage() {
	fmt.Fprintln(os.Stderr, `Использование: eopds backup <команда>

Команды:
  run      сделать резервную копию (--dir, --password, --full, --volume-mb, --volume-books)
  list     показать тома в каталоге копий (--dir)
  verify   проверить целостность копии (--dir, --password)
  restore  восстановить книги из копии (--dir, --password, --metadata-only, --root)

Каталог копий по умолчанию — EOPDS_BACKUP_DIR или <config>/bak.`)
}

// backupCtx возвращает контекст, отменяемый по Ctrl+C.
func backupCtx() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// backupStore подключается к БД по конфигурации приложения.
func backupStore(ctx context.Context, log *slog.Logger) (store.Store, config.Config, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, cfg, err
	}
	if !config.Configured(cfg) {
		return nil, cfg, fmt.Errorf("база данных не настроена: заполните config.json или переменные EOPDS_DB_*")
	}
	st, err := openWithRetry(ctx, cfg, log, 5, 2*time.Second)
	if err != nil {
		return nil, cfg, err
	}
	return st, cfg, nil
}

func backupLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
}

func backupRun(args []string) error {
	var (
		dir         string
		password    string
		full        bool
		volumeMB    int
		volumeBooks int
	)
	fs := flag.NewFlagSet("backup run", flag.ContinueOnError)
	fs.StringVar(&dir, "dir", "", "каталог хранения копий (по умолчанию из настроек)")
	fs.StringVar(&password, "password", "", "пароль архива (пусто — без шифрования)")
	fs.BoolVar(&full, "full", false, "полная копия (не докладывать только новое)")
	fs.IntVar(&volumeMB, "volume-mb", 0, "предел размера тома в мегабайтах (0 — по умолчанию)")
	fs.IntVar(&volumeBooks, "volume-books", 0, "предел числа книг в томе (0 — по умолчанию)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, cancel := backupCtx()
	defer cancel()
	log := backupLog()
	st, cfg, err := backupStore(ctx, log)
	if err != nil {
		return err
	}
	defer st.Close()

	if dir == "" {
		dir = cfg.BackupStorage()
	}
	opts := backup.Options{
		Dir:         dir,
		Password:    password,
		Incremental: !full,
		VolumeBytes: int64(volumeMB) << 20,
		VolumeBooks: volumeBooks,
		Now:         time.Now().UTC(),
		OnProgress: func(copied int) {
			if copied%50 == 0 {
				log.Info("копирование книг", "скопировано", copied)
			}
		},
	}
	res, err := backup.Run(ctx, st, opts)
	if err != nil {
		return err
	}
	for _, v := range res.Volumes {
		log.Info("том готов", "архив", v.Archive, "книг", v.Books, "байт", v.ArchiveSize, "шифрован", v.Encrypted)
	}
	log.Info("резервное копирование завершено", "книг скопировано", res.BooksCopied,
		"пропущено (уже в копии)", res.BooksSkipped, "томов", len(res.Volumes), "ошибок", len(res.Failures))
	for _, f := range res.Failures {
		log.Warn("книга не скопирована", "причина", f)
	}
	if len(res.Failures) > 0 {
		return fmt.Errorf("не все книги скопированы: %d ошибок", len(res.Failures))
	}
	return nil
}

func backupList(args []string) error {
	var dir string
	fs := flag.NewFlagSet("backup list", flag.ContinueOnError)
	fs.StringVar(&dir, "dir", "", "каталог хранения копий")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if dir == "" {
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		dir = cfg.BackupStorage()
	}
	volumes, err := backup.ListVolumes(dir)
	if err != nil {
		return err
	}
	if len(volumes) == 0 {
		fmt.Printf("Томов нет: %s\n", dir)
		return nil
	}
	totalBooks, totalBytes := 0, int64(0)
	for _, v := range volumes {
		enc := "нет"
		if v.Info.Encrypted {
			enc = "да"
		}
		created := ""
		if !v.Info.CreatedAt.IsZero() {
			created = v.Info.CreatedAt.Format("2006-01-02 15:04")
		}
		fmt.Printf("%s  %-16s книг %-5d  %8.1f МБ  шифрован: %s  %s\n",
			v.Archive, created, v.Info.Books, float64(v.Info.ArchiveSize)/(1<<20), enc, v.Info.AppVersion)
		totalBooks += v.Info.Books
		totalBytes += v.Info.ArchiveSize
	}
	fmt.Printf("Всего: томов %d, книг %d, %.1f МБ\n", len(volumes), totalBooks, float64(totalBytes)/(1<<20))
	return nil
}

func backupVerify(args []string) error {
	var dir, password string
	fs := flag.NewFlagSet("backup verify", flag.ContinueOnError)
	fs.StringVar(&dir, "dir", "", "каталог хранения копий")
	fs.StringVar(&password, "password", "", "пароль архива")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, cancel := backupCtx()
	defer cancel()
	if dir == "" {
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		dir = cfg.BackupStorage()
	}
	log := backupLog()
	issues, err := backup.Verify(ctx, dir, password, func(done, total int) {
		if total > 0 && done == total {
			log.Info("проверено томов", "всего", total)
		}
	})
	if err != nil {
		return err
	}
	if len(issues) == 0 {
		fmt.Println("Целостность копии: замечаний нет.")
		return nil
	}
	for _, is := range issues {
		key := ""
		if is.Key != "" {
			key = " [" + is.Key + "]"
		}
		fmt.Printf("%s%s: %s\n", is.Volume, key, is.Problem)
	}
	return fmt.Errorf("найдено замечаний: %d", len(issues))
}

func backupRestore(args []string) error {
	var (
		dir          string
		password     string
		metadataOnly bool
		root         string
	)
	fs := flag.NewFlagSet("backup restore", flag.ContinueOnError)
	fs.StringVar(&dir, "dir", "", "каталог хранения копий")
	fs.StringVar(&password, "password", "", "пароль архива")
	fs.BoolVar(&metadataOnly, "metadata-only", false, "восстановить только записи каталога, без файлов")
	fs.StringVar(&root, "root", "", "каталог библиотеки (по умолчанию из настроек)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, cancel := backupCtx()
	defer cancel()
	log := backupLog()
	st, cfg, err := backupStore(ctx, log)
	if err != nil {
		return err
	}
	defer st.Close()
	if dir == "" {
		dir = cfg.BackupStorage()
	}
	if root == "" {
		root = st.LibraryRoot()
	}
	res, err := backup.Restore(ctx, st, backup.RestoreOptions{
		Dir:          dir,
		Password:     password,
		Root:         root,
		MetadataOnly: metadataOnly,
	}, func(done, total int) {
		if total > 0 && done > 0 {
			log.Info("восстановление", "том", done, "из", total)
		}
	})
	if err != nil {
		return err
	}
	log.Info("восстановление завершено", "книг восстановлено", res.Restored,
		"только метаданные", res.Metadata, "уже было в библиотеке", res.Skipped, "ошибок", len(res.Failures))
	for _, f := range res.Failures {
		log.Warn("книга не восстановлена", "причина", f)
	}
	if len(res.Failures) > 0 {
		return fmt.Errorf("не все книги восстановлены: %d ошибок", len(res.Failures))
	}
	return nil
}
