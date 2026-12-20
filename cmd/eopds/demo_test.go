package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/iAHTOH/eopds/internal/platform/config"
)

func TestDemoSnapshotRestoresCatalogueAndAccounts(t *testing.T) {
	cfg := config.Default()
	cfg.ConfigDir = t.TempDir()
	cfg.RootLib = t.TempDir()
	cfg.DBType = config.DBSQLite
	cfg.DemoMode = true
	book := `<FictionBook><description><title-info><book-title>Demo book</book-title>
<author><first-name>Test</first-name><last-name>Author</last-name></author><lang>en</lang>
</title-info></description><body><section><p>Demo text.</p></section></body></FictionBook>`
	if err := os.WriteFile(filepath.Join(cfg.RootLib, "book.fb2"), []byte(book), 0o600); err != nil {
		t.Fatal(err)
	}
	log := slog.Default()
	ctx := context.Background()
	if err := buildDemoSeed(ctx, cfg, log); err != nil {
		t.Fatal(err)
	}
	first, closeFirst, err := openDemoSnapshot(ctx, cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFirst()
	userID, err := first.CreateManagedUser(ctx, "visitor", "", "temporary", "reader", false)
	if err != nil || userID == 0 {
		t.Fatalf("temporary account: %v", err)
	}
	if _, err := first.ClearLibrary(ctx); err != nil {
		t.Fatal(err)
	}

	second, closeSecond, err := openDemoSnapshot(ctx, cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	defer closeSecond()
	stats, err := second.Stats(ctx)
	if err != nil || stats.Books != 1 {
		t.Fatalf("restored catalogue: %+v, %v", stats, err)
	}
	if _, err := second.GetUserByUsername(ctx, "visitor"); err == nil {
		t.Fatal("temporary account survived the reset")
	}
	for _, role := range []string{"admin", "moderator", "reader"} {
		u, err := second.GetUserByUsername(ctx, role)
		if err != nil || u.Role != role {
			t.Fatalf("restored role %s: %+v, %v", role, u, err)
		}
	}
}
