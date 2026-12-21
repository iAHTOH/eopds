package store

import (
	"context"
	"testing"
	"time"
)

func TestQueryCacheServesPreviousWhileRefreshing(t *testing.T) {
	var cache queryCache[string, int]
	ctx := t.Context()
	load := func(context.Context) (int, error) { return 1, nil }
	if value, err := cache.get(ctx, "key", 0, load); err != nil || value != 1 {
		t.Fatalf("initial: %d, %v", value, err)
	}
	started, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	refresh := func(context.Context) (int, error) {
		close(started)
		<-release
		close(finished)
		return 2, nil
	}
	if value, err := cache.get(ctx, "key", time.Minute, refresh); err != nil || value != 1 {
		t.Fatalf("during refresh: %d, %v", value, err)
	}
	<-started
	if value, err := cache.get(ctx, "key", time.Minute, refresh); err != nil || value != 1 {
		t.Fatalf("concurrent refresh: %d, %v", value, err)
	}
	cache.mu.Lock()
	oldDone := cache.entries["key"].loading
	cache.mu.Unlock()
	cache.clear()
	if value, err := cache.get(ctx, "key", time.Minute, func(context.Context) (int, error) { return 3, nil }); err != nil || value != 3 {
		t.Fatalf("after invalidation: %d, %v", value, err)
	}
	close(release)
	<-finished
	<-oldDone
	if value, err := cache.get(ctx, "key", time.Minute, load); err != nil || value != 3 {
		t.Fatalf("old refresh replaced newer data: %d, %v", value, err)
	}
}

func TestLibraryPageCacheInvalidatedAfterImport(t *testing.T) {
	st := newTestStore(t).(*DBStore)
	ctx := t.Context()
	book := IngestBook{RelPath: ".", Filename: "test.fb2", Format: "fb2", Title: "Абрикос"}
	if _, err := st.ImportBook(ctx, book); err != nil {
		t.Fatal(err)
	}
	roots, err := st.ListRootCatalogs(ctx)
	if err != nil || len(roots) != 1 || roots[0].Books != 1 {
		t.Fatalf("roots: %+v, %v", roots, err)
	}
	index, err := st.BookByPrefixIndex(ctx, 1, "", 1)
	if err != nil || len(index) != 1 || index[0].Key != "а" || index[0].Count != 1 {
		t.Fatalf("alphabet: %+v, %v", index, err)
	}
	index[0].Count = 999
	index, err = st.BookByPrefixIndex(ctx, 1, "", 0)
	if err != nil || len(index) != 1 || index[0].Count != 1 {
		t.Fatalf("caller mutated cached data: %+v, %v", index, err)
	}
	book.Filename, book.Title = "other.fb2", "Ананас"
	if _, err := st.ImportBook(ctx, book); err != nil {
		t.Fatal(err)
	}
	roots, err = st.ListRootCatalogs(ctx)
	if err != nil || len(roots) != 1 || roots[0].Books != 2 {
		t.Fatalf("roots after import: %+v, %v", roots, err)
	}
	index, err = st.BookByPrefixIndex(ctx, 1, "", 0)
	if err != nil || len(index) != 1 || index[0].Count != 2 {
		t.Fatalf("alphabet after import: %+v, %v", index, err)
	}
}

func TestPageCacheWorkerStopsWithStore(t *testing.T) {
	st := newTestStore(t).(*DBStore)
	if _, err := st.ImportBook(t.Context(), IngestBook{RelPath: ".", Filename: "test.epub", Format: "epub", Title: "Test"}); err != nil {
		t.Fatal(err)
	}
	st.StartPageCache()
	deadline := time.Now().Add(2 * time.Second)
	for {
		st.randomBooks.mu.Lock()
		entry := st.randomBooks.entries[struct{}{}]
		ready := entry != nil && entry.valid && len(entry.value) == 1
		st.randomBooks.mu.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("random pool was not prepared in the background")
		}
		time.Sleep(time.Millisecond)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-st.pageWarmDone:
	default:
		t.Fatal("background worker still running after close")
	}
}
