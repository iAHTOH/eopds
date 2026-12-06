package store

import (
	"context"
	"testing"
)

// TestPruneCatalogsKeepsUsedAndParents — prune удаляет только пустые листья,
// оставляя каталоги с книгами и их родителей.
func TestPruneCatalogsKeepsUsedAndParents(t *testing.T) {
	plain := newTestStore(t)
	st := plain.(*DBStore)
	ctx := context.Background()

	// Дерево: root -> fb2 (есть книга), root -> empty (ничего).
	batch := []IngestBook{
		{RelPath: "fb2", Filename: "a.fb2", Title: "A", Format: "fb2"},
		{RelPath: "fb2/sub", Filename: "b.fb2", Title: "B", Format: "fb2"},
	}
	if _, err := st.ImportBooks(ctx, batch); err != nil {
		t.Fatalf("import: %v", err)
	}
	// Пустой каталог, который должен исчезнуть.
	if _, err := st.db.ExecContext(ctx,
		"INSERT INTO catalogs (parent_id, name, path, kind) VALUES (NULL, 'empty', 'empty', 0)"); err != nil {
		t.Fatalf("insert empty catalog: %v", err)
	}

	removed, err := st.PruneCatalogs(ctx)
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1 (только пустой лист)", removed)
	}
	var left int
	if err := st.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM catalogs WHERE path IN ('fb2', 'fb2/sub')").Scan(&left); err != nil {
		t.Fatalf("count: %v", err)
	}
	if left != 2 {
		t.Fatalf("осталось %d каталогов с книгами, want 2", left)
	}
	var gone int
	if err := st.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM catalogs WHERE path = 'empty'").Scan(&gone); err != nil {
		t.Fatalf("count empty: %v", err)
	}
	if gone != 0 {
		t.Fatalf("пустой каталог не удалён")
	}
}
