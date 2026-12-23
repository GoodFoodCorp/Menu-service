//go:build integration

package postgres

import (
	"context"
	"testing"
)

func TestMigrateIsIdempotentAndCreatesSchema(t *testing.T) {
	url := newSchema(t)
	for i := 1; i <= 2; i++ { // the second run must be a no-op, not an error
		if err := Migrate(url); err != nil {
			t.Fatalf("Migrate run %d: %v", i, err)
		}
	}
	pool, err := Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	for _, table := range []string{"menu_items", "menu_plans", "menu_plan_dishes", "menu_categories",
		"menu_item_tenant_overrides", "menu_plan_tenant_overrides", "menu_item_recipes"} {
		var ok bool
		if err := pool.QueryRow(context.Background(),
			`SELECT to_regclass(current_schema() || '.' || $1) IS NOT NULL`, table).Scan(&ok); err != nil || !ok {
			t.Errorf("table %s missing (err=%v)", table, err)
		}
	}
	var version int
	var dirty bool
	if err := pool.QueryRow(context.Background(), `SELECT version, dirty FROM schema_migrations`).Scan(&version, &dirty); err != nil {
		t.Fatal(err)
	}
	if version != 7 || dirty {
		t.Errorf("schema_migrations = (%d, dirty=%v), want (7, false)", version, dirty)
	}
}

func TestMigrateSeedsDefaultCategories(t *testing.T) {
	pool := testPool(t)
	cats, err := NewCategoryRepository(pool).List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(cats) != 5 || cats[0].Name != "Burgers" || cats[4].Name != "Boissons" {
		t.Errorf("seeded categories = %+v", cats)
	}
}

func TestSchemaConstraints(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewMenuRepository(pool)

	bad := newItem("", "Free", "Burgers", 1)
	bad.PriceCents = 0
	if err := repo.Create(ctx, bad); err == nil {
		t.Error("price_cents = 0 must violate the CHECK constraint")
	}
	dup := mustCreate(t, repo, newItem("", "Dup", "Burgers", 1))
	if err := repo.Create(ctx, dup); err == nil {
		t.Error("duplicate primary key must be rejected")
	}
	// a plan cannot reference an unknown dish (foreign key)
	plan := &planFixture{}
	if err := NewMenuPlanRepository(pool).Create(ctx, plan.build("", "Ghost", []string{"00000000-0000-0000-0000-0000000000aa"})); err == nil {
		t.Error("menu_plan_dishes must reject an unknown dish")
	}
}
