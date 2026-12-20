package store

import (
	"context"
	"fmt"

	"github.com/iAHTOH/eopds/internal/platform/config"
)

// SnapshotSQLite creates a standalone database file, including committed WAL data.
func (s *DBStore) SnapshotSQLite(ctx context.Context, path string) error {
	if s.kind != config.DBSQLite {
		return fmt.Errorf("store: snapshot requires SQLite")
	}
	if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
		return fmt.Errorf("store: snapshot SQLite: %w", err)
	}
	return nil
}
