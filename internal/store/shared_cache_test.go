package store

import (
	"context"
	"fmt"
	"testing"
)

// TestSharedCatalogCacheAcrossBatches — общий кэш каталогов экономит
// повторные SELECT между пачками ImportBooks.
//
// Регрессия: кэш создавался заново на каждую пачку (500 книг), поэтому
// родительские каталоги (например fb2.Flibusta.Net у тысяч ZIP) запрашивались
// многократно: на стенде было 1.4 млн idx_scan при 89k каталогов.
func TestSharedCatalogCacheAcrossBatches(t *testing.T) {
	plain := newTestStore(t)
	st := plain.(*DBStore)
	ctx := context.Background()
	ResetIngestCaches()
	t.Cleanup(ResetIngestCaches)

	// Книги в разных ZIP-архивах одного родителя: каталог-родитель общий.
	mk := func(i int) []IngestBook {
		return []IngestBook{{
			RelPath:  fmt.Sprintf("fb2.Net/%d.zip", i),
			Filename: "book.fb2",
			Title:    fmt.Sprintf("T%d", i),
			Format:   "fb2",
		}}
	}
	// Первая пачка создаёт родителя и каталог архива.
	if _, err := st.ImportBooks(ctx, mk(1)); err != nil {
		t.Fatalf("batch1: %v", err)
	}
	// Вторая пачка: родитель должен браться из общего кэша, а не из БД.
	if _, err := st.ImportBooks(ctx, mk(2)); err != nil {
		t.Fatalf("batch2: %v", err)
	}

	var n int
	if err := st.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM catalogs WHERE path = 'fb2.Net'").Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 1 {
		t.Fatalf("каталог-родитель создан %d раз, want 1", n)
	}

	// Общий кэш должен содержать родителя после обеих пачек.
	sharedIngestMu.Lock()
	_, ok := sharedCatalogs["fb2.Net"]
	sharedIngestMu.Unlock()
	if !ok {
		t.Fatalf("родительский каталог не попал в общий кэш")
	}
}

// TestResetIngestCachesClears — сброс очищает общий кэш (нужен после
// очистки библиотеки: id становятся недействительными).
func TestResetIngestCachesClears(t *testing.T) {
	ResetIngestCaches()
	sharedIngestMu.Lock()
	sharedCatalogs["x/y"] = 42
	sharedIngestMu.Unlock()

	ResetIngestCaches()

	sharedIngestMu.Lock()
	n := len(sharedCatalogs)
	sharedIngestMu.Unlock()
	if n != 0 {
		t.Fatalf("после сброса в кэше осталось %d записей", n)
	}
}

// TestClearLibraryResetsCache — ClearLibrary обязана сбрасывать кэш,
// иначе следующий скан положит книги на удалённые id каталогов.
func TestClearLibraryResetsCache(t *testing.T) {
	plain := newTestStore(t)
	st := plain.(*DBStore)
	ctx := context.Background()
	ResetIngestCaches()
	t.Cleanup(ResetIngestCaches)

	if _, err := st.ImportBooks(ctx, []IngestBook{{
		RelPath: "a/b", Filename: "x.fb2", Title: "X", Format: "fb2",
	}}); err != nil {
		t.Fatalf("import: %v", err)
	}
	sharedIngestMu.Lock()
	before := len(sharedCatalogs)
	sharedIngestMu.Unlock()
	if before == 0 {
		t.Fatalf("кэш каталогов пуст после импорта")
	}

	if _, err := st.ClearLibrary(ctx); err != nil {
		t.Fatalf("clear: %v", err)
	}

	sharedIngestMu.Lock()
	after := len(sharedCatalogs)
	sharedIngestMu.Unlock()
	if after != 0 {
		t.Fatalf("после очистки в кэше осталось %d каталогов", after)
	}
}
