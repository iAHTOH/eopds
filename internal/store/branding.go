package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/iAHTOH/eopds/internal/platform/config"
)

// Branding хранит пользовательские тексты и изображения. Пустое поле включает встроенное значение.
type Branding struct {
	Title   string // название сайта
	Tagline string // подпись под названием в шапке
	About   string // текст главной страницы (абзацы через пустую строку)

	// Logo — логотип как есть (PNG/JPEG/GIF). IsSet — сохранён ли свой.
	Logo     []byte
	LogoType string // image/png | image/jpeg | image/gif
	LogoETag string // тег кэша (?v=…)

	// Hero — картинка главной страницы хранится файлом (см. web-слой),
	// здесь только метаданные.
	HeroUpdatedAt int64 // unix ms загрузки (0 — свой не загружен)
	HeroW         int   // ширина, px
	HeroH         int   // высота, px

	UpdatedAt string // RFC3339 ('' — не сохранялось)
}

func (s *DBStore) BrandingLogo(ctx context.Context) ([]byte, string, error) {
	q := "SELECT logo, logo_type FROM branding WHERE id = 1"
	var (
		data []byte
		typ  string
	)
	if err := s.db.QueryRowContext(ctx, q).Scan(&data, &typ); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", ErrNotFound
		}
		return nil, "", fmt.Errorf("store: branding logo: %w", err)
	}
	if len(data) == 0 {
		return nil, "", ErrNotFound
	}
	return data, typ, nil
}

// GetBranding читает брендирование (пустые значения, если не задано).
// Логотип не читается: для него есть BrandingLogo.
func (s *DBStore) GetBranding(ctx context.Context) (Branding, error) {
	return s.branding.get(ctx, struct{}{}, pageCacheTTL, s.loadBranding)
}

func (s *DBStore) loadBranding(ctx context.Context) (Branding, error) {
	q := "SELECT title, tagline, about, logo_type, logo_etag, " +
		"hero_updated_at, hero_w, hero_h, " + s.updatedAtText() + " FROM branding WHERE id = 1"
	var b Branding
	err := s.db.QueryRowContext(ctx, q).Scan(&b.Title, &b.Tagline, &b.About,
		&b.LogoType, &b.LogoETag, &b.HeroUpdatedAt, &b.HeroW, &b.HeroH, &b.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Branding{}, nil
	}
	if err != nil {
		return Branding{}, fmt.Errorf("store: get branding: %w", err)
	}
	return b, nil
}

// SaveBrandingTexts сохраняет тексты брендирования (картинки не трогает).
func (s *DBStore) SaveBrandingTexts(ctx context.Context, b Branding, updatedBy int64) error {
	q := fmt.Sprintf("UPDATE branding SET title = %s, tagline = %s, about = %s, "+
		"updated_at = %s, updated_by_id = %s WHERE id = 1",
		s.ph(1), s.ph(2), s.ph(3), s.nowExpr(), s.ph(4))
	if _, err := s.db.ExecContext(ctx, q, b.Title, b.Tagline, b.About, nullID(updatedBy)); err != nil {
		return fmt.Errorf("store: save branding: %w", err)
	}
	s.branding.clear()
	return nil
}

// SetBrandingLogo сохраняет логотип; пустые data/etag — удаляют его.
func (s *DBStore) SetBrandingLogo(ctx context.Context, data []byte, typ, etag string, updatedBy int64) error {
	q := fmt.Sprintf("UPDATE branding SET logo = %s, logo_type = %s, logo_etag = %s, "+
		"updated_at = %s, updated_by_id = %s WHERE id = 1",
		s.ph(1), s.ph(2), s.ph(3), s.nowExpr(), s.ph(4))
	var blob any
	if len(data) > 0 {
		blob = data
	}
	if _, err := s.db.ExecContext(ctx, q, blob, typ, etag, nullID(updatedBy)); err != nil {
		return fmt.Errorf("store: set branding logo: %w", err)
	}
	s.branding.clear()
	return nil
}

// SetBrandingHero фиксирует метаданные картинки главной (0 — «нет картинки»).
func (s *DBStore) SetBrandingHero(ctx context.Context, updatedAt int64, w, h int, updatedBy int64) error {
	q := fmt.Sprintf("UPDATE branding SET hero_updated_at = %s, hero_w = %s, hero_h = %s, "+
		"updated_at = %s, updated_by_id = %s WHERE id = 1",
		s.ph(1), s.ph(2), s.ph(3), s.nowExpr(), s.ph(4))
	if _, err := s.db.ExecContext(ctx, q, updatedAt, w, h, nullID(updatedBy)); err != nil {
		return fmt.Errorf("store: set branding hero: %w", err)
	}
	s.branding.clear()
	return nil
}

// updatedAtText читает updated_at строкой RFC3339 UTC. В PostgreSQL столбец
// имеет тип timestamptz: простое COALESCE(updated_at, ”) падает на приведении
// пустой строки к метке времени, а сырое значение приходит не в том виде,
// который ждёт шаблон.
func (s *DBStore) updatedAtText() string {
	if s.kind == config.DBPostgres {
		return `COALESCE(to_char(updated_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '')`
	}
	return `COALESCE(updated_at, '')`
}

// nowExpr — текущее время UTC для присваивания в updated_at
// (диалект-специфично): в PostgreSQL столбец типа timestamptz, и текст
// to_char в него не присваивается («column is of type timestamp with time
// zone but expression is of type text»), поэтому там просто now().
func (s *DBStore) nowExpr() string {
	if s.kind == config.DBPostgres {
		return `now()`
	}
	return `strftime('%Y-%m-%dT%H:%M:%SZ','now')`
}

// nullID — NULL при updatedBy <= 0 (аноним/система).
func nullID(id int64) any {
	if id > 0 {
		return id
	}
	return nil
}
