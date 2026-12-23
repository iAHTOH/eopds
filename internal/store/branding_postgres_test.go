package store

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/platform/config"
)

// Брендирование на PostgreSQL: updated_at там timestamptz, а не строка, как
// в SQLite. Проверяем на живой базе, что чтение отдаёт RFC3339, а запись
// текстов, логотипа и картинки главной не падает на типе столбца.
func TestBrandingPostgresTimestamps(t *testing.T) {
	dsn := os.Getenv("EOPDS_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("EOPDS_TEST_POSTGRES_DSN is not set")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)

	ctx := context.Background()
	st := &DBStore{db: db, kind: config.DBPostgres}

	if _, err := db.ExecContext(ctx, `INSERT INTO branding (id) VALUES (1) ON CONFLICT (id) DO NOTHING`); err != nil {
		t.Fatalf("подготовка строки branding: %v", err)
	}
	t.Cleanup(func() {
		// Возвращаем пустую строку, чтобы не оставлять мусор в базе.
		_, _ = db.ExecContext(context.Background(), `UPDATE branding SET title = '', tagline = '', about = '',
			logo = NULL, logo_type = '', logo_etag = '', hero_updated_at = 0, hero_w = 0, hero_h = 0,
			updated_by_id = NULL WHERE id = 1`)
	})

	if err := st.SaveBrandingTexts(ctx, Branding{Title: "Проверка", Tagline: "Подпись", About: "Текст"}, 0); err != nil {
		t.Fatalf("SaveBrandingTexts: %v", err)
	}
	got, err := st.GetBranding(ctx)
	if err != nil {
		t.Fatalf("GetBranding: %v", err)
	}
	if got.Title != "Проверка" || got.Tagline != "Подпись" || got.About != "Текст" {
		t.Errorf("тексты не сохранились: %+v", got)
	}
	if _, err := time.Parse(time.RFC3339, got.UpdatedAt); err != nil {
		t.Errorf("UpdatedAt = %q, ожидалась метка времени RFC3339: %v", got.UpdatedAt, err)
	}

	if err := st.SetBrandingLogo(ctx, []byte("png"), "image/png", "etag-1", 0); err != nil {
		t.Fatalf("SetBrandingLogo: %v", err)
	}
	if err := st.SetBrandingHero(ctx, time.Now().UnixMilli(), 640, 480, 0); err != nil {
		t.Fatalf("SetBrandingHero: %v", err)
	}
	if _, err := st.GetBranding(ctx); err != nil {
		t.Fatalf("GetBranding после записи картинок: %v", err)
	}
}
