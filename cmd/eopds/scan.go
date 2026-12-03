// Пакет main — подкоманда сканирования (eopds scan).
//
// Сканер обходит файловую систему и ZIP-архивы, извлекает метаданные книг
// (FB2) и пишет их потоком JSON Lines в stdout (см. internal/events/emit).
// Логи и диагностика — в stderr (internal/platform/logx).
package main

// runScan — запуск сканера: eopds scan --root /library --workers 8.
import (
	"fmt"

	"flag"
	"github.com/iAHTOH/eopds/internal/platform/version"
	"os"
	"runtime"
	"strings"

	"github.com/iAHTOH/eopds/internal/events/emit"
	"github.com/iAHTOH/eopds/internal/platform/logx"
	"github.com/iAHTOH/eopds/internal/service/scanning/walk"
)

func runScan(args []string) error {
	var (
		root     string
		workers  int
		zipScan  bool
		extsStr  string
		debug    bool
		levelStr string
	)

	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	fs.StringVar(&root, "root", "", "Корневой каталог библиотеки (EOPDS_ROOT_LIB)")
	fs.IntVar(&workers, "workers", 0, "Число параллельных воркеров (0 = NumCPU)")
	fs.BoolVar(&zipScan, "zip", true, "Сканировать ZIP-архивы")
	fs.StringVar(&extsStr, "exts", ".fb2", "Расширения книг через запятую (например: .fb2)")
	fs.BoolVar(&debug, "debug", false, "Подробные отладочные логи (эквивалент --level debug)")
	fs.StringVar(&levelStr, "level", "info", "Уровень логов: error|warn|info|debug")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if root == "" {
		// allow positional root as convenience
		if fs.NArg() > 0 {
			root = fs.Arg(0)
		}
	}
	if root == "" {
		return fmt.Errorf("--root is required")
	}

	if workers <= 0 {
		workers = runtime.NumCPU()
	}

	level := logx.ParseLevel(levelStr)
	if debug {
		level = logx.LevelDebug
	}
	logger := logx.New(level)

	exts := parseExts(extsStr)

	em := emit.New(os.Stdout)
	defer em.Flush()

	opts := walk.Options{
		Root:    root,
		Workers: workers,
		Zip:     zipScan,
		Exts:    exts,
		Debug:   debug,
		Logger:  logger,
		Emitter: em,
	}

	logger.Infof("main", "eopds scan starting (version=%s, go=%s)", version.Version, runtime.Version())
	walk.Run(opts)
	if err := em.Flush(); err != nil {
		logger.Errorf("main", "flush error: %v", err)
		return err
	}
	return nil
}

func parseExts(s string) []string {
	if strings.TrimSpace(s) == "" {
		return []string{".fb2"}
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !strings.HasPrefix(p, ".") {
			p = "." + p
		}
		out = append(out, strings.ToLower(p))
	}
	return out
}
