//go:build integration

package postgres

import (
	"context"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"goodfood/menu-service/internal/domain"
)

type planFixture struct{}

func (planFixture) build(tenant, name string, dishes []string) *domain.MenuPlan {
	return &domain.MenuPlan{
		ID: uuid.NewString(), TenantID: tenant, Name: name, PriceCents: 1500,
		Emoji: "x", Available: true, SortOrder: 1, DishIDs: dishes,
	}
}

func TestMenuPlanRepositoryLifecycleAndDishOrder(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	items, plans := NewMenuRepository(pool), NewMenuPlanRepository(pool)
	tenant := uuid.NewString()
	d1 := mustCreate(t, items, newItem(tenant, "Burger", "Burgers", 1))
	d2 := mustCreate(t, items, newItem(tenant, "Fries", "Sides", 2))
	d3 := mustCreate(t, items, newItem(tenant, "Cola", "Boissons", 3))

	plan := planFixture{}.build(tenant, "Menu Burger", []string{d3.ID, d1.ID, d2.ID})
	if err := plans.Create(ctx, plan); err != nil {
		t.Fatal(err)
	}
	got, err := plans.GetByID(ctx, plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.DishIDs, []string{d3.ID, d1.ID, d2.ID}) {
		t.Errorf("dish order not preserved: %v", got.DishIDs)
	}

	// Update replaces the dish list in one transaction
	plan.Name, plan.DishIDs = "Menu Mini", []string{d2.ID}
	if err := plans.Update(ctx, plan); err != nil {
		t.Fatal(err)
	}
	got, _ = plans.GetByID(ctx, plan.ID)
	if got.Name != "Menu Mini" || !reflect.DeepEqual(got.DishIDs, []string{d2.ID}) {
		t.Errorf("update not persisted: %+v", got)
	}

	// a failing update (unknown dish) rolls back: old dishes are kept
	bad := *plan
	bad.DishIDs = []string{d1.ID, uuid.NewString()}
	if err := plans.Update(ctx, &bad); err == nil {
		t.Fatal("update with unknown dish must fail")
	}
	got, _ = plans.GetByID(ctx, plan.ID)
	if !reflect.DeepEqual(got.DishIDs, []string{d2.ID}) {
		t.Errorf("failed update was not rolled back: %v", got.DishIDs)
	}

	// a failing create leaves no orphan plan row
	orphan := planFixture{}.build(tenant, "Orphan", []string{uuid.NewString()})
	if err := plans.Create(ctx, orphan); err == nil {
		t.Fatal("create with unknown dish must fail")
	}
	if _, err := plans.GetByID(ctx, orphan.ID); !isCode(err, domain.ErrCodeNotFound) {
		t.Errorf("rolled-back plan is visible: %v", err)
	}

	// deleting a dish cascades out of the plan; deleting the plan cascades its links
	if err := items.Delete(ctx, d2.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = plans.GetByID(ctx, plan.ID)
	if len(got.DishIDs) != 0 {
		t.Errorf("dish link survived dish deletion: %v", got.DishIDs)
	}
	if err := plans.Delete(ctx, plan.ID); err != nil {
		t.Fatal(err)
	}
	if err := plans.Delete(ctx, plan.ID); !isCode(err, domain.ErrCodeNotFound) {
		t.Errorf("second delete = %v, want not found", err)
	}
	if err := plans.Update(ctx, plan); !isCode(err, domain.ErrCodeNotFound) {
		t.Errorf("update of a missing plan = %v, want not found", err)
	}
}

func TestMenuPlanRepositoryScopesAndOverrides(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	items, plans := NewMenuRepository(pool), NewMenuPlanRepository(pool)
	a, b := uuid.NewString(), uuid.NewString()
	d := mustCreate(t, items, newItem("", "Global dish", "Burgers", 1))

	global := planFixture{}.build("", "Global menu", []string{d.ID})
	own := planFixture{}.build(a, "A menu", []string{d.ID})
	own.SortOrder = 2
	off := planFixture{}.build(a, "A off", []string{d.ID})
	off.SortOrder, off.Available = 3, false
	for _, p := range []*domain.MenuPlan{global, own, off} {
		if err := plans.Create(ctx, p); err != nil {
			t.Fatal(err)
		}
	}

	list, _ := plans.ListAvailableByTenant(ctx, a)
	if len(list) != 2 || list[0].Name != "Global menu" || list[1].Name != "A menu" {
		t.Errorf("ListAvailableByTenant(a) = %+v", list)
	}
	if list, _ = plans.ListAvailableByTenant(ctx, b); len(list) != 1 {
		t.Errorf("tenant b sees %d plans, want 1", len(list))
	}
	if list, _ = plans.ListByScope(ctx, a); len(list) != 2 {
		t.Errorf("ListByScope(a) = %d plans, want 2 (incl. unavailable)", len(list))
	}
	if n, _ := plans.MaxSortOrder(ctx, a); n != 3 {
		t.Errorf("MaxSortOrder(a) = %d, want 3", n)
	}

	if hidden, err := plans.ToggleTenantOverride(ctx, a, global.ID); err != nil || !hidden {
		t.Fatalf("toggle = (%v, %v)", hidden, err)
	}
	if list, _ = plans.ListAvailableByTenant(ctx, a); len(list) != 1 || list[0].Name != "A menu" {
		t.Errorf("hidden global plan still listed: %+v", list)
	}
	view, err := plans.ListGlobalWithOverridesFor(ctx, a)
	if err != nil || len(view) != 1 || !view[0].HiddenForViewer || !reflect.DeepEqual(view[0].DishIDs, []string{d.ID}) {
		t.Errorf("overrides view = %+v (%v)", view, err)
	}
	if view, _ = plans.ListGlobalWithOverridesFor(ctx, b); view[0].HiddenForViewer {
		t.Error("override of a leaked to b")
	}
	if hidden, _ := plans.ToggleTenantOverride(ctx, a, global.ID); hidden {
		t.Error("second toggle must show the plan again")
	}
}

func TestCategoryRepository(t *testing.T) {
	ctx := context.Background()
	repo := NewCategoryRepository(testPool(t))

	max, err := repo.MaxSortOrder(ctx)
	if err != nil || max != 5 {
		t.Fatalf("MaxSortOrder = %d (%v), want 5 (seeded)", max, err)
	}
	c, _ := domain.NewCategory("Entrées", max+1)
	if err := repo.Create(ctx, c); err != nil {
		t.Fatal(err)
	}
	cats, _ := repo.List(ctx)
	if len(cats) != 6 || cats[5].Name != "Entrées" {
		t.Errorf("List = %+v", cats)
	}

	// UNIQUE(name) is translated into a validation error
	dup, _ := domain.NewCategory("Entrées", 99)
	if err := repo.Create(ctx, dup); !isCode(err, domain.ErrCodeValidation) {
		t.Errorf("duplicate category = %v, want validation error", err)
	}

	if err := repo.Delete(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, c.ID); !isCode(err, domain.ErrCodeNotFound) {
		t.Errorf("second delete = %v, want not found", err)
	}
}

func TestRecipeRepository(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	items, recipes := NewMenuRepository(pool), NewRecipeRepository(pool)
	a, b := uuid.NewString(), uuid.NewString()
	dish := mustCreate(t, items, newItem("", "Global burger", "Burgers", 1))
	other := mustCreate(t, items, newItem(a, "Salad", "Salades", 2))
	flour, beef, lettuce := uuid.NewString(), uuid.NewString(), uuid.NewString()

	if got, err := recipes.Get(ctx, a, dish.ID); err != nil || len(got) != 0 {
		t.Fatalf("Get on a dish without recipe = %v (%v)", got, err)
	}

	lines := []domain.RecipeLine{
		{StockItemID: flour, StockItemName: "Flour", Unit: "kg", Quantity: 0.125},
		{StockItemID: beef, StockItemName: "Beef", Unit: "kg", Quantity: 1.5},
	}
	if err := recipes.Replace(ctx, a, dish.ID, lines); err != nil {
		t.Fatal(err)
	}
	got, _ := recipes.Get(ctx, a, dish.ID)
	want := []domain.RecipeLine{ // ordered by ingredient name
		{StockItemID: beef, StockItemName: "Beef", Unit: "kg", Quantity: 1.5},
		{StockItemID: flour, StockItemName: "Flour", Unit: "kg", Quantity: 0.125},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Get = %+v, want %+v", got, want)
	}
	if got, _ := recipes.Get(ctx, b, dish.ID); len(got) != 0 {
		t.Errorf("recipe leaked to another tenant: %+v", got)
	}

	// Replace swaps the whole recipe; an invalid line rolls everything back
	bad := []domain.RecipeLine{
		{StockItemID: lettuce, StockItemName: "Lettuce", Unit: "kg", Quantity: 2},
		{StockItemID: beef, StockItemName: "Beef", Unit: "kg", Quantity: 0}, // CHECK quantity > 0
	}
	if err := recipes.Replace(ctx, a, dish.ID, bad); err == nil {
		t.Fatal("quantity 0 must violate the CHECK constraint")
	}
	if got, _ := recipes.Get(ctx, a, dish.ID); !reflect.DeepEqual(got, want) {
		t.Errorf("failed Replace was not rolled back: %+v", got)
	}
	if err := recipes.Replace(ctx, a, dish.ID, []domain.RecipeLine{
		{StockItemID: lettuce, StockItemName: "Lettuce", Unit: "kg", Quantity: 2}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := recipes.Get(ctx, a, dish.ID); len(got) != 1 || got[0].StockItemID != lettuce {
		t.Errorf("Replace did not swap the recipe: %+v", got)
	}

	// the same global dish carries an independent recipe per tenant
	if err := recipes.Replace(ctx, b, dish.ID, lines[:1]); err != nil {
		t.Fatal(err)
	}
	if err := recipes.Replace(ctx, a, other.ID, []domain.RecipeLine{
		{StockItemID: lettuce, StockItemName: "Lettuce", Unit: "kg", Quantity: 1}}); err != nil {
		t.Fatal(err)
	}
	lookup, err := recipes.Lookup(ctx, a, []string{dish.ID, other.ID, uuid.NewString()})
	if err != nil || len(lookup) != 2 || len(lookup[dish.ID]) != 1 || len(lookup[other.ID]) != 1 {
		t.Errorf("Lookup = %+v (%v)", lookup, err)
	}
	if lookup, _ := recipes.Lookup(ctx, a, nil); len(lookup) != 0 {
		t.Errorf("Lookup(nil) = %+v", lookup)
	}

	using, err := recipes.DishesUsingStockItems(ctx, a, []string{lettuce, flour})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(using, map[string][]string{lettuce: {"Global burger", "Salad"}}) {
		t.Errorf("DishesUsingStockItems = %+v", using)
	}
	if using, _ := recipes.DishesUsingStockItems(ctx, a, nil); len(using) != 0 {
		t.Errorf("DishesUsingStockItems(nil) = %+v", using)
	}

	// empty list deletes; deleting the dish cascades
	if err := recipes.Replace(ctx, a, dish.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := recipes.Get(ctx, a, dish.ID); len(got) != 0 {
		t.Errorf("recipe not deleted: %+v", got)
	}
	if err := items.Delete(ctx, other.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM menu_item_recipes WHERE menu_item_id = $1`, other.ID).Scan(&n); err != nil || n != 0 {
		t.Errorf("recipe rows left after dish delete: %d (%v)", n, err)
	}
}
