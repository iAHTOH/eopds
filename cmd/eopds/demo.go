package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/iAHTOH/eopds/internal/account/auth"
	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/service/scanning/scansvc"
	"github.com/iAHTOH/eopds/internal/store"
	"github.com/iAHTOH/eopds/internal/web"
)

const demoSeedName = "demo-seed.sqlite"
const demoSeedMarker = "demo.seed"

func buildDemoSeed(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	// Stage on the seed volume so publishing the snapshot is one rename.
	dir, err := os.MkdirTemp(cfg.ConfigDir, ".demo-seed-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	next := cfg
	next.ConfigDir = dir
	next.DBPath = filepath.Join(dir, "build.sqlite")
	st, err := store.Open(ctx, next, web.LoggerAdapter(log))
	if err != nil {
		return err
	}
	defer st.Close()
	for _, name := range []string{"admin", "moderator", "reader"} {
		hash, err := auth.HashPassword(name)
		if err != nil {
			return err
		}
		if name == "admin" {
			_, err = st.CreateRootAdmin(ctx, name, hash, "")
		} else {
			_, err = st.CreateManagedUser(ctx, name, "", hash, name, false)
		}
		if err != nil {
			return err
		}
	}
	result, err := scansvc.Run(ctx, st, scansvc.Options{
		Roots: []string{cfg.RootLib}, Zip: true, Workers: 1,
	})
	if err != nil {
		return err
	}
	if result.BooksCreated == 0 || result.ImportErrors > 0 || result.Cancelled {
		return fmt.Errorf("demo seed: found %d, imported %d, errors %d", result.BooksFound, result.BooksCreated, result.ImportErrors)
	}
	if err := st.SetSetting(ctx, demoSeedMarker, "1", 0); err != nil {
		return err
	}
	path := filepath.Join(dir, "seed.sqlite")
	if err := st.(*store.DBStore).SnapshotSQLite(ctx, path); err != nil {
		return err
	}
	if err := os.Chmod(path, 0o400); err != nil {
		return err
	}
	if err := os.Rename(path, filepath.Join(cfg.ConfigDir, demoSeedName)); err != nil {
		return err
	}
	log.Info("demo seed prepared", "books", result.BooksCreated)
	return nil
}

func refreshDemoSeed(args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if !cfg.DemoMode {
		return fmt.Errorf("demo-seed requires DEMO_MODE=true")
	}
	if len(args) == 1 && args[0] == "--if-missing" {
		if _, err := os.Stat(filepath.Join(cfg.ConfigDir, demoSeedName)); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else if len(args) != 0 {
		return fmt.Errorf("usage: eopds demo-seed [--if-missing]")
	}
	return buildDemoSeed(context.Background(), cfg, slog.Default())
}

func openDemoSnapshot(ctx context.Context, cfg config.Config, log *slog.Logger) (store.Store, func(), error) {
	dir, err := os.MkdirTemp("", "eopds-demo-")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	next := cfg
	next.ConfigDir = dir
	next.DBPath = filepath.Join(dir, "demo.sqlite")
	raw, err := os.ReadFile(filepath.Join(cfg.ConfigDir, demoSeedName))
	if err == nil {
		err = os.WriteFile(next.DBPath, raw, 0o600)
	}
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	st, err := store.Open(ctx, next, web.LoggerAdapter(log))
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	closeStore := func() {
		_ = st.Close()
		cleanup()
	}
	value, err := st.GetSetting(ctx, demoSeedMarker)
	if err != nil || value != "1" {
		closeStore()
		return nil, nil, fmt.Errorf("database is not an EOPDS demo baseline")
	}
	return st, closeStore, nil
}

func serveDemo(cfg config.Config) error {
	log := slog.Default()
	sigCtx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()
	ctx, cancel := context.WithCancel(sigCtx)
	defer cancel()

	if _, err := os.Stat(filepath.Join(cfg.ConfigDir, demoSeedName)); errors.Is(err, os.ErrNotExist) {
		if err := buildDemoSeed(ctx, cfg, log); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	srv, err := web.New(cfg, log)
	if err != nil {
		return err
	}
	st, closeStore, err := openDemoSnapshot(ctx, cfg, log)
	if err != nil {
		return err
	}
	srv.SetAppContext(ctx)
	srv.SetStore(st)
	st.StartPageCache()

	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { closeStore() }()
		ticker := time.NewTicker(30 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				next, closeNext, err := openDemoSnapshot(ctx, cfg, log)
				if err != nil {
					log.Error("demo reset", "err", err)
					continue
				}
				srv.ReplaceDemoStore(next)
				closeStore()
				next.StartPageCache()
				closeStore = closeNext
				log.Info("demo data reset")
			}
		}
	}()

	err = runHTTP(ctx, cancel, nil, func() error {
		// Демо-снапшот закрывает store сам в defer горутины выше.
		<-done
		return nil
	}, func() error { return nil }, cfg, srv, log)
	cancel()
	<-done
	return err
}
