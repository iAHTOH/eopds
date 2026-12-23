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
	"github.com/iAHTOH/eopds/internal/platform/version"
	"github.com/iAHTOH/eopds/internal/service/backup"
	"github.com/iAHTOH/eopds/internal/store"
)

// runBackup — резервное копирование пользовательских данных из командной
// строки:
//
//	eopds backup run     [--dir DIR] [--password PW]
//	eopds backup list    [--dir DIR]
//	eopds backup verify  [--dir DIR] [--password PW]
//	eopds backup restore --dir DIR --file FILE [--password PW] [--yes]
//
// Те же операции есть в интерфейсе («Настройки → Резервное копирование»);
// CLI нужен там, где интерфейса нет, и для восстановления на сервере.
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
  run      сделать копию пользовательских данных (--dir, --password)
  list     показать копии в каталоге (--dir)
  verify   проверить копии (--dir, --password)
  restore  восстановить копию (--dir, --file, --password, --yes)

Копия — архив ГГГГММДД-ЧЧММСС.eopds (zip) с файлом eopds-backup.json
внутри; копии прежнего формата eopds-users-*.json тоже читаются.

В копию входят только пользовательские данные: пользователи, полки,
закладки, оценки, отзывы, сообщения, настройки, брендинг, ручные жанры.
Книги и метаданные библиотеки восстанавливаются сканированием.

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
		dir      string
		password string
	)
	fs := flag.NewFlagSet("backup run", flag.ContinueOnError)
	fs.StringVar(&dir, "dir", "", "каталог хранения копий (по умолчанию из настроек)")
	fs.StringVar(&password, "password", "", "пароль шифрования (пусто — без шифрования)")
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
	res, err := backup.Create(ctx, st, backup.Options{
		Dir:        dir,
		FilesDir:   cfg.ConfigDir,
		Password:   password,
		AppVersion: version.Version,
		Now:        time.Now().UTC(),
	})
	if err != nil {
		return err
	}
	log.Info("копия готова", "файл", res.Name, "байт", res.Size,
		"книг-скелетов", res.Books, "строк", res.Rows, "файлов", res.Files, "шифрована", res.Encrypted)
	fmt.Printf("Копия: %s\n", res.Path)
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
	copies, err := backup.List(dir)
	if err != nil {
		return err
	}
	if len(copies) == 0 {
		fmt.Printf("Копий нет: %s\n", dir)
		return nil
	}
	var totalBytes int64
	for _, c := range copies {
		enc := "нет"
		if c.Encrypted {
			enc = "да"
		}
		created := ""
		if !c.CreatedAt.IsZero() {
			created = c.CreatedAt.Format("2006-01-02 15:04")
		}
		note := ""
		if c.Err != "" {
			note = "  [" + c.Err + "]"
		}
		fmt.Printf("%s  %-16s книг %-5d  %8.1f КБ  шифрована: %s  %s%s\n",
			c.Name, created, c.Books, float64(c.Size)/1024, enc, c.AppVersion, note)
		totalBytes += c.Size
	}
	fmt.Printf("Всего: копий %d, %.1f КБ\n", len(copies), float64(totalBytes)/1024)
	return nil
}

func backupVerify(args []string) error {
	var dir, password string
	fs := flag.NewFlagSet("backup verify", flag.ContinueOnError)
	fs.StringVar(&dir, "dir", "", "каталог хранения копий")
	fs.StringVar(&password, "password", "", "пароль шифрования")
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
			log.Info("проверено копий", "всего", total)
		}
	})
	if err != nil {
		return err
	}
	if len(issues) == 0 {
		fmt.Println("Проверка копий: замечаний нет.")
		return nil
	}
	for _, is := range issues {
		fmt.Printf("%s (%s): %s\n", is.File, is.Level, is.Text)
	}
	return fmt.Errorf("найдено замечаний: %d", len(issues))
}

func backupRestore(args []string) error {
	var (
		dir      string
		file     string
		password string
		yes      bool
	)
	fs := flag.NewFlagSet("backup restore", flag.ContinueOnError)
	fs.StringVar(&dir, "dir", "", "каталог хранения копий")
	fs.StringVar(&file, "file", "", "файл копии (имя в каталоге или полный путь)")
	fs.StringVar(&password, "password", "", "пароль шифрования")
	fs.BoolVar(&yes, "yes", false, "подтвердить восстановление без вопроса")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if file == "" {
		return fmt.Errorf("не указан файл копии: --file FILE")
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
	path := file
	if !strings.ContainsRune(file, os.PathSeparator) {
		if path, err = backup.ResolveCopyPath(dir, file); err != nil {
			return err
		}
	}
	if !yes {
		fmt.Fprintf(os.Stderr, "Восстановление заменит все пользовательские данные в базе\nсодержимым %s\nПродолжить? [y/N]: ", path)
		var answer string
		if _, err := fmt.Scanln(&answer); err != nil || (answer != "y" && answer != "Y" && answer != "yes" && answer != "да") {
			return fmt.Errorf("восстановление отменено")
		}
	}
	res, err := backup.Restore(ctx, st, backup.RestoreOptions{
		Path:       path,
		Dir:        dir,
		FilesDir:   cfg.ConfigDir,
		Password:   password,
		SafetyCopy: true,
		AppVersion: version.Version,
		Now:        time.Now().UTC(),
	}, func(stage string) {
		switch stage {
		case "safety":
			log.Info("страховочная копия текущего состояния")
		case "restore":
			log.Info("запись данных копии в базу")
		case "files":
			log.Info("возврат файлов пользователей")
		}
	})
	if err != nil {
		return err
	}
	log.Info("восстановление завершено", "пользователей", res.Users, "книг-скелетов", res.Books,
		"строк", res.Rows, "файлов", res.Files, "страховочная копия", res.Safety)
	fmt.Println("Готово. Если в библиотеке не хватало книг, запустите её сканирование: метаданные подтянутся в те же записи.")
	return nil
}
