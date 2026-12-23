//go:build integration

package postgres

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"goodfood/menu-service/internal/domain"
)

// withSearchPath returns url with the PostgreSQL search_path set to schema.
func withSearchPath(url, schema string) string {
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	return url + sep + "search_path=" + schema
}

func testURL(t *testing.T) string {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	return url
}

// newSchema creates a throwaway schema (dropped at the end of the test) and
// returns the database URL scoped to it. The global catalog (tenant_id NULL) is
// shared by every restaurant, so each test gets its own schema to stay
// independent of the other tests and of previous runs.
func newSchema(t *testing.T) string {
	t.Helper()
	url := testURL(t)
	ctx := context.Background()
	admin, err := Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	schema := "t_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, fmt.Sprintf(`CREATE SCHEMA %s`, schema)); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), fmt.Sprintf(`DROP SCHEMA %s CASCADE`, schema))
		admin.Close()
	})
	return withSearchPath(url, schema)
}

// testPool returns a pool on a freshly migrated, private schema.
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := newSchema(t)
	if err := Migrate(url); err != nil {
		t.Fatal(err)
	}
	pool, err := Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func newItem(tenant, name, category string, sortOrder int) *domain.MenuItem {
	return &domain.MenuItem{
		ID: uuid.NewString(), TenantID: tenant, Name: name, Description: "desc",
		PriceCents: 990, Category: category, Emoji: "x", Available: true,
		SortOrder: sortOrder, Ingredients: []string{"a", "b"},
	}
}

func mustCreate(t *testing.T, r *MenuRepository, m *domain.MenuItem) *domain.MenuItem {
	t.Helper()
	if err := r.Create(context.Background(), m); err != nil {
		t.Fatalf("create %q: %v", m.Name, err)
	}
	return m
}

func names(items []domain.MenuItem) []string {
	out := make([]string, len(items))
	for i, m := range items {
		out[i] = m.Name
	}
	return out
}

func isCode(err error, code domain.ErrorCode) bool {
	e, ok := err.(*domain.Error)
	return ok && e.Code == code
}
