package web

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/store"
)

type pageQueryStore struct {
	store.Store
	statsCalls    int
	brandingCalls int
	rankings      []string
}

func (s *pageQueryStore) Stats(ctx context.Context) (store.Stats, error) {
	s.statsCalls++
	return s.Store.Stats(ctx)
}

func (s *pageQueryStore) GetBranding(ctx context.Context) (store.Branding, error) {
	s.brandingCalls++
	return s.Store.GetBranding(ctx)
}

func (s *pageQueryStore) PopularBooks(_ context.Context, kind string, _, _ int, _ bool) (store.LibraryPage, error) {
	s.rankings = append(s.rankings, kind)
	return store.LibraryPage{Items: []store.LibraryBook{{ID: 1, Title: "Проверка рейтинга " + kind}}}, nil
}

func TestDashboardQueriesStayOnDashboard(t *testing.T) {
	srv, st := newTestServer(t)
	queries := &pageQueryStore{Store: st}
	srv.SetStore(queries)

	home := do(t, srv, http.MethodGet, "/", nil, nil)
	if home.Code != http.StatusOK || queries.statsCalls != 0 || len(queries.rankings) != 0 {
		t.Fatalf("home: status %d, stats calls %d, ranking calls %v", home.Code, queries.statsCalls, queries.rankings)
	}
	if queries.brandingCalls != 1 {
		t.Fatalf("home reads branding %d times, want 1", queries.brandingCalls)
	}

	admin := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	dashboard := do(t, srv, http.MethodGet, "/dashboard", nil, admin)
	if dashboard.Code != http.StatusOK || queries.statsCalls != 1 {
		t.Fatalf("dashboard: status %d, stats calls %d", dashboard.Code, queries.statsCalls)
	}
	want := []string{store.PopularByDownloads, store.PopularByRating}
	if !slices.Equal(queries.rankings, want) {
		t.Fatalf("dashboard rankings: %v, want %v", queries.rankings, want)
	}
	for _, kind := range want {
		if !strings.Contains(dashboard.Body.String(), "Проверка рейтинга "+kind) {
			t.Errorf("dashboard did not render ranking %q", kind)
		}
	}
}
