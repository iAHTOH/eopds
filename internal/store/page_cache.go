package store

import (
	"context"
	"database/sql"
	"slices"
	"sync"
	"time"
)

const pageCacheTTL = 2 * time.Minute

// Cache entries belong to one DBStore. A removed entry cannot be republished
// by a refresh that started before the library changed.
type queryCache[K comparable, V any] struct {
	mu      sync.Mutex
	entries map[K]*queryCacheEntry[V]
}

type queryCacheEntry[V any] struct {
	value   V
	until   time.Time
	valid   bool
	loading chan struct{}
}

func (c *queryCache[K, V]) get(ctx context.Context, key K, ttl time.Duration, load func(context.Context) (V, error)) (V, error) {
	for {
		c.mu.Lock()
		entry := c.entries[key]
		if entry != nil && entry.valid && time.Now().Before(entry.until) {
			value := entry.value
			c.mu.Unlock()
			return value, nil
		}
		if entry != nil && entry.loading != nil {
			if entry.valid {
				value := entry.value
				c.mu.Unlock()
				return value, nil
			}
			done := entry.loading
			c.mu.Unlock()
			select {
			case <-done:
				continue
			case <-ctx.Done():
				var zero V
				return zero, ctx.Err()
			}
		}
		if entry == nil {
			if c.entries == nil {
				c.entries = make(map[K]*queryCacheEntry[V])
			}
			// Prefixes are controlled by clients. Keep the cache bounded.
			if len(c.entries) >= 256 {
				for k, candidate := range c.entries {
					if candidate.loading == nil {
						delete(c.entries, k)
						break
					}
				}
				if len(c.entries) >= 256 {
					c.mu.Unlock()
					return load(ctx)
				}
			}
			entry = &queryCacheEntry[V]{}
			c.entries[key] = entry
		}
		entry.loading = make(chan struct{})
		refresh := func(ctx context.Context) (V, error) {
			value, err := load(ctx)
			c.mu.Lock()
			defer c.mu.Unlock()
			if err == nil {
				entry.value, entry.valid = value, true
				entry.until = time.Now().Add(ttl)
			} else if entry.valid {
				entry.until = time.Now().Add(5 * time.Second)
			} else if c.entries[key] == entry {
				delete(c.entries, key)
			}
			close(entry.loading)
			entry.loading = nil
			return value, err
		}
		if entry.valid {
			value := entry.value
			c.mu.Unlock()
			go func() {
				refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
				defer cancel()
				_, _ = refresh(refreshCtx)
			}()
			return value, nil
		}
		c.mu.Unlock()
		return refresh(ctx)
	}
}

func (c *queryCache[K, V]) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = nil
}

func (s *DBStore) invalidateBookCards() {
	s.randomBooks.clear()
	s.recentBooks.clear()
}

func (s *DBStore) InvalidateLibraryCache() {
	s.invalidateBookCards()
	s.rootCatalogs.clear()
	s.prefixCounts.clear()
	s.rootPrefixes.clear()
	s.wakePageCache()
}

// StartPageCache warms shared catalogue data and rotates the random cards
// independently of HTTP requests. Close stops the worker before closing SQL.
func (s *DBStore) StartPageCache() {
	s.pageWarmMu.Lock()
	defer s.pageWarmMu.Unlock()
	if s.pageWarmCancel != nil || s.pageWarmClosed {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.pageWarmCancel = cancel
	s.pageWarmWake = make(chan struct{}, 1)
	s.pageWarmDone = make(chan struct{})
	go s.pageCacheLoop(ctx, s.pageWarmWake, s.pageWarmDone)
}

func (s *DBStore) wakePageCache() {
	s.pageWarmMu.Lock()
	defer s.pageWarmMu.Unlock()
	if s.pageWarmWake != nil {
		select {
		case s.pageWarmWake <- struct{}{}:
		default:
		}
	}
}

func (s *DBStore) stopPageCache() {
	s.pageWarmMu.Lock()
	s.pageWarmClosed = true
	cancel, done := s.pageWarmCancel, s.pageWarmDone
	s.pageWarmMu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

func (s *DBStore) pageCacheLoop(ctx context.Context, wake <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	var previous []LibraryBook
	position := 0
	warmShared := true
	for ctx.Err() == nil {
		runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		if warmShared {
			_, _ = s.GetBranding(runCtx)
			_, _ = s.ListRootCatalogs(runCtx)
			_, _ = s.RecentBooks(runCtx, 3)
			_, _ = s.PrefixIndex(runCtx, "books", "search_title", 1, "", 0)
			_, _ = s.PrefixIndex(runCtx, "authors", "search_full_name", 1, "", 0)
			_, _ = s.PrefixIndex(runCtx, "series", "search_title", 1, "", 0)
		}
		if warmShared || time.Since(time.Unix(s.randomBookSeen.Load(), 0)) < 5*time.Minute {
			books, err := s.randomBooks.get(runCtx, struct{}{}, time.Minute, s.pickRandomBooks)
			if err == nil && len(books) > 0 {
				if !slices.EqualFunc(previous, books, func(a, b LibraryBook) bool { return a.ID == b.ID }) {
					position = 0
				}
				position = s.warmRandomCards(runCtx, books, position)
				previous = books
			}
		}
		cancel()
		warmShared = false
		select {
		case <-ctx.Done():
			return
		case <-wake:
			warmShared = true
			previous = nil
		case <-ticker.C:
		}
	}
}

// A single worker warms a small batch at a time to bound archive I/O.
func (s *DBStore) warmRandomCards(ctx context.Context, books []LibraryBook, position int) int {
	if !s.prefetchMu.TryLock() {
		return position
	}
	defer s.prefetchMu.Unlock()
	s.randomBooks.mu.Lock()
	entry := s.randomBooks.entries[struct{}{}]
	current := entry != nil && len(entry.value) > 0 && &entry.value[0] == &books[0]
	s.randomBooks.mu.Unlock()
	if !current || position >= len(books) {
		return position
	}
	updated := slices.Clone(books)
	changed := false
	end := min(position+16, len(books))
	for position < end && ctx.Err() == nil {
		book := &updated[position]
		_, coverErr := s.BookThumbnail(ctx, book.ID)
		if needsBookMetadata(book) {
			var annotation string
			var translator sql.NullString
			var annotationLoaded sql.NullInt64
			if err := s.db.QueryRowContext(ctx, "SELECT annotation, annotation_loaded, translator FROM books WHERE id="+s.ph(1), book.ID).
				Scan(&annotation, &annotationLoaded, &translator); err == nil {
				book.Annotation = annotation
				book.AnnotationLoaded = annotationLoaded.Valid && annotationLoaded.Int64 != 0
				book.Translator, book.TranslatorLoaded = translator.String, translator.Valid
				if coverErr == nil && needsBookMetadata(book) {
					_ = s.LoadBookMetadata(ctx, book)
				}
				changed = true
			}
		}
		position++
	}
	if changed {
		s.randomBooks.mu.Lock()
		entry := s.randomBooks.entries[struct{}{}]
		if entry != nil && len(entry.value) > 0 && &entry.value[0] == &books[0] {
			entry.value = updated
		}
		s.randomBooks.mu.Unlock()
	}
	return position
}
