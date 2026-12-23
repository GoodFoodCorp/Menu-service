//go:build integration

package postgres

import (
	"context"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"goodfood/menu-service/internal/domain"
)

func TestMenuRepositoryCRUD(t *testing.T) {
	ctx := context.Background()
	repo := NewMenuRepository(testPool(t))
	tenant := uuid.NewString()

	item := newItem(tenant, "Burger", "Burgers", 1)
	item.Allergens = []string{"gluten", "milk"}
	item.ImageDataURL = "data:image/png;base64,AAAA"
	mustCreate(t, repo, item)

	got, err := repo.GetByID(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, item) {
		t.Errorf("round trip mismatch:\n got  %+v\n want %+v", got, item)
	}

	item.Name, item.PriceCents, item.Available = "Cheeseburger", 1290, false
	item.ImageDataURL, item.Allergens = "", nil
	if err := repo.Update(ctx, item); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.GetByID(ctx, item.ID)
	if got.Name != "Cheeseburger" || got.PriceCents != 1290 || got.Available || got.ImageDataURL != "" || len(got.Allergens) != 0 {
		t.Errorf("update not persisted: %+v", got)
	}

	if err := repo.Delete(ctx, item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetByID(ctx, item.ID); !isCode(err, domain.ErrCodeNotFound) {
		t.Errorf("GetByID after delete = %v, want not found", err)
	}
	if err := repo.Delete(ctx, item.ID); !isCode(err, domain.ErrCodeNotFound) {
		t.Errorf("second Delete = %v, want not found", err)
	}
	if err := repo.Update(ctx, item); !isCode(err, domain.ErrCodeNotFound) {
		t.Errorf("Update of a missing item = %v, want not found", err)
	}
}

func TestMenuRepositoryTenantIsolationAndGlobalCatalog(t *testing.T) {
	ctx := context.Background()
	repo := NewMenuRepository(testPool(t))
	a, b := uuid.NewString(), uuid.NewString()

	mustCreate(t, repo, newItem(a, "A-2", "Burgers", 2))
	mustCreate(t, repo, newItem(a, "A-1", "Burgers", 1))
	hidden := newItem(a, "A-off", "Burgers", 3)
	hidden.Available = false
	mustCreate(t, repo, hidden)
	mustCreate(t, repo, newItem(b, "B-1", "Pizzas", 1))
	mustCreate(t, repo, newItem("", "Global-1", "Salades", 0))

	// customer view: own available dishes + global catalog, sorted, never other tenants
	list, err := repo.ListAvailableByTenant(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Global-1", "A-1", "A-2"}; !reflect.DeepEqual(names(list), want) {
		t.Errorf("ListAvailableByTenant(a) = %v, want %v", names(list), want)
	}

	// manager view: own items only (incl. unavailable), no global ones
	own, _ := repo.ListByScope(ctx, a)
	if want := []string{"A-1", "A-2", "A-off"}; !reflect.DeepEqual(names(own), want) {
		t.Errorf("ListByScope(a) = %v, want %v", names(own), want)
	}
	global, _ := repo.ListByScope(ctx, "")
	if want := []string{"Global-1"}; !reflect.DeepEqual(names(global), want) {
		t.Errorf("ListByScope(global) = %v, want %v", names(global), want)
	}

	if n, _ := repo.CountByTenant(ctx, a); n != 3 {
		t.Errorf("CountByTenant(a) = %d, want 3", n)
	}
	if n, _ := repo.MaxSortOrder(ctx, a); n != 3 {
		t.Errorf("MaxSortOrder(a) = %d, want 3", n)
	}
	if n, _ := repo.MaxSortOrder(ctx, uuid.NewString()); n != 0 {
		t.Errorf("MaxSortOrder(empty scope) = %d, want 0", n)
	}
}

func TestMenuRepositoryTenantOverrides(t *testing.T) {
	ctx := context.Background()
	repo := NewMenuRepository(testPool(t))
	a, b := uuid.NewString(), uuid.NewString()
	g := mustCreate(t, repo, newItem("", "Global", "Burgers", 1))

	hiddenNow, err := repo.ToggleTenantOverride(ctx, a, g.ID)
	if err != nil || !hiddenNow {
		t.Fatalf("first toggle = (%v, %v), want hidden", hiddenNow, err)
	}
	if list, _ := repo.ListAvailableByTenant(ctx, a); len(list) != 0 {
		t.Errorf("tenant a still sees the hidden global dish: %v", names(list))
	}
	if list, _ := repo.ListAvailableByTenant(ctx, b); len(list) != 1 {
		t.Errorf("tenant b must still see the global dish: %v", names(list))
	}

	withOverrides, err := repo.ListGlobalWithOverridesFor(ctx, a)
	if err != nil || len(withOverrides) != 1 || !withOverrides[0].HiddenForViewer {
		t.Errorf("overrides view for a = %+v (%v)", withOverrides, err)
	}
	withOverrides, _ = repo.ListGlobalWithOverridesFor(ctx, b)
	if len(withOverrides) != 1 || withOverrides[0].HiddenForViewer {
		t.Errorf("overrides view for b = %+v", withOverrides)
	}

	hiddenNow, err = repo.ToggleTenantOverride(ctx, a, g.ID)
	if err != nil || hiddenNow {
		t.Fatalf("second toggle = (%v, %v), want shown again", hiddenNow, err)
	}
	if list, _ := repo.ListAvailableByTenant(ctx, a); len(list) != 1 {
		t.Errorf("dish not visible again: %v", names(list))
	}

	// ON DELETE CASCADE: deleting the dish removes the overrides
	if _, err := repo.ToggleTenantOverride(ctx, a, g.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := repo.pool.QueryRow(ctx, `SELECT count(*) FROM menu_item_tenant_overrides`).Scan(&n); err != nil || n != 0 {
		t.Errorf("overrides left after dish delete: %d (%v)", n, err)
	}
}

func TestMenuRepositoryListByIDs(t *testing.T) {
	ctx := context.Background()
	repo := NewMenuRepository(testPool(t))
	x := mustCreate(t, repo, newItem(uuid.NewString(), "X", "Burgers", 1))
	y := mustCreate(t, repo, newItem(uuid.NewString(), "Y", "Pizzas", 1))

	got, err := repo.ListByIDs(ctx, []string{x.ID, y.ID, uuid.NewString()})
	if err != nil || len(got) != 2 {
		t.Fatalf("ListByIDs = %v (%v), want 2 items (unknown id skipped)", names(got), err)
	}
	if got, _ := repo.ListByIDs(ctx, []string{}); len(got) != 0 {
		t.Errorf("empty id list returned %v", names(got))
	}
}

func TestMenuRepositorySearchAvailable(t *testing.T) {
	ctx := context.Background()
	repo := NewMenuRepository(testPool(t))
	a := uuid.NewString()

	mustCreate(t, repo, newItem(a, "Crème brûlée", "Desserts", 1))
	mustCreate(t, repo, newItem(a, "Tarte crémeuse", "Desserts", 2))
	mustCreate(t, repo, newItem(a, "100% Beef", "Burgers", 3))
	off := newItem(a, "Creme cachée", "Desserts", 4)
	off.Available = false
	mustCreate(t, repo, off)
	g := mustCreate(t, repo, newItem("", "Global Cream", "Desserts", 5))
	if _, err := repo.ToggleTenantOverride(ctx, a, g.ID); err != nil {
		t.Fatal(err)
	}

	matches, err := repo.SearchAvailable(ctx, domain.FoldSearch("CRÈME"), 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range matches {
		got = append(got, m.Item.Name)
	}
	// accent-insensitive; prefix matches first, then alphabetical; unavailable excluded
	if want := []string{"Crème brûlée", "Tarte crémeuse"}; !reflect.DeepEqual(got, want) {
		t.Errorf("search creme = %v, want %v", got, want)
	}

	// matches on the category too, reports the restaurants that hid a global dish
	matches, _ = repo.SearchAvailable(ctx, "desserts", 10)
	if len(matches) != 3 {
		t.Fatalf("category search = %d matches, want 3", len(matches))
	}
	for _, m := range matches {
		if m.Item.ID == g.ID && !reflect.DeepEqual(m.HiddenIn, []string{a}) {
			t.Errorf("HiddenIn = %v, want [%s]", m.HiddenIn, a)
		}
	}

	if matches, _ = repo.SearchAvailable(ctx, "desserts", 1); len(matches) != 1 {
		t.Errorf("limit not applied: %d", len(matches))
	}
	// % and _ typed by a customer are literal, not wildcards
	if matches, _ = repo.SearchAvailable(ctx, "%", 10); len(matches) != 1 || matches[0].Item.Name != "100% Beef" {
		t.Errorf("literal %% search = %+v", matches)
	}
	if matches, _ = repo.SearchAvailable(ctx, "_", 10); len(matches) != 0 {
		t.Errorf("literal _ search = %+v", matches)
	}
}
