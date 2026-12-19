package application

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"goodfood/menu-service/internal/domain"
)

func planInput(name string, dishIDs ...string) domain.MenuPlanInput {
	return domain.MenuPlanInput{Name: name, PriceCents: 1500, Available: true, DishIDs: dishIDs}
}

func mustDish(t *testing.T, uc *UseCases, actor Actor, name string) *domain.MenuItem {
	t.Helper()
	item, err := uc.CreateItem(context.Background(), actor, validInput(name))
	require.NoError(t, err)
	return item
}

func TestMenuPlanLifecycle_Manager(t *testing.T) {
	ctx := context.Background()
	uc := newUC()
	dish := mustDish(t, uc, managerA, "Burger")

	plan, err := uc.CreateMenuPlan(ctx, managerA, planInput("Menu Burger", dish.ID))
	require.NoError(t, err)
	assert.Equal(t, restaurantA, plan.TenantID)

	updated, err := uc.UpdateMenuPlan(ctx, managerA, plan.ID, planInput("Menu XL", dish.ID))
	require.NoError(t, err)
	assert.Equal(t, "Menu XL", updated.Name)

	toggled, err := uc.ToggleMenuPlanAvailability(ctx, managerA, plan.ID)
	require.NoError(t, err)
	assert.False(t, toggled.Available)

	mine, err := uc.ListMyMenuPlans(ctx, managerA)
	require.NoError(t, err)
	require.Len(t, mine, 1)

	require.NoError(t, uc.DeleteMenuPlan(ctx, managerA, plan.ID))
	mine, err = uc.ListMyMenuPlans(ctx, managerA)
	require.NoError(t, err)
	assert.Empty(t, mine)
}

func TestMenuPlan_AdminListIsGlobalOnlyAndFranchiseeSeesGlobal(t *testing.T) {
	ctx := context.Background()
	uc := newUC()
	global := mustDish(t, uc, headOffice, "Global")
	own := mustDish(t, uc, managerA, "Own")

	gp, err := uc.CreateMenuPlan(ctx, headOffice, planInput("Global menu", global.ID))
	require.NoError(t, err)
	_, err = uc.CreateMenuPlan(ctx, managerA, planInput("Own menu", own.ID, global.ID))
	require.NoError(t, err)

	admin, err := uc.ListMyMenuPlans(ctx, headOffice)
	require.NoError(t, err)
	assert.Len(t, admin, 1)

	franchisee, err := uc.ListMyMenuPlans(ctx, managerA)
	require.NoError(t, err)
	assert.Len(t, franchisee, 2, "own menu plus read-only global catalog")

	// A franchisee hides a global menu through an override, not by editing it.
	hidden, err := uc.ToggleMenuPlanAvailability(ctx, managerA, gp.ID)
	require.NoError(t, err)
	assert.True(t, hidden.HiddenForViewer)
	assert.True(t, hidden.Available, "the shared menu itself is untouched")
	again, err := uc.ToggleMenuPlanAvailability(ctx, managerA, gp.ID)
	require.NoError(t, err)
	assert.False(t, again.HiddenForViewer)
}

func TestMenuPlan_ForbiddenAndNotFound(t *testing.T) {
	ctx := context.Background()
	uc := newUC()
	dishA := mustDish(t, uc, managerA, "A")
	global := mustDish(t, uc, headOffice, "G")
	planA, err := uc.CreateMenuPlan(ctx, managerA, planInput("Plan A", dishA.ID))
	require.NoError(t, err)
	planG, err := uc.CreateMenuPlan(ctx, headOffice, planInput("Plan G", global.ID))
	require.NoError(t, err)

	isCode := func(err error, code domain.ErrorCode) {
		t.Helper()
		var de *domain.Error
		require.ErrorAs(t, err, &de)
		assert.Equal(t, code, de.Code)
	}

	// Actor without a usable role.
	_, err = uc.ListMyMenuPlans(ctx, customer)
	isCode(err, domain.ErrCodeForbidden)
	_, err = uc.UpdateMenuPlan(ctx, customer, planA.ID, planInput("x", dishA.ID))
	isCode(err, domain.ErrCodeForbidden)
	isCode(uc.DeleteMenuPlan(ctx, customer, planA.ID), domain.ErrCodeForbidden)
	_, err = uc.ToggleMenuPlanAvailability(ctx, customer, planA.ID)
	isCode(err, domain.ErrCodeForbidden)

	// Another restaurant's menu, and a global one for a franchisee.
	_, err = uc.UpdateMenuPlan(ctx, managerB, planA.ID, planInput("x", dishA.ID))
	isCode(err, domain.ErrCodeForbidden)
	_, err = uc.UpdateMenuPlan(ctx, managerA, planG.ID, planInput("x", dishA.ID))
	isCode(err, domain.ErrCodeForbidden)
	isCode(uc.DeleteMenuPlan(ctx, managerB, planA.ID), domain.ErrCodeForbidden)
	_, err = uc.ToggleMenuPlanAvailability(ctx, managerB, planA.ID)
	isCode(err, domain.ErrCodeForbidden)
	_, err = uc.ToggleMenuPlanAvailability(ctx, headOffice, planA.ID)
	isCode(err, domain.ErrCodeForbidden)

	// Unknown ids.
	_, err = uc.UpdateMenuPlan(ctx, managerA, "missing", planInput("x", dishA.ID))
	isCode(err, domain.ErrCodeNotFound)
	isCode(uc.DeleteMenuPlan(ctx, managerA, "missing"), domain.ErrCodeNotFound)
	_, err = uc.ToggleMenuPlanAvailability(ctx, managerA, "missing")
	isCode(err, domain.ErrCodeNotFound)

	// Dish selection errors on create and update.
	_, err = uc.CreateMenuPlan(ctx, managerA, planInput("x", "unknown-dish"))
	isCode(err, domain.ErrCodeValidation)
	_, err = uc.UpdateMenuPlan(ctx, managerA, planA.ID, planInput("x", "unknown-dish"))
	isCode(err, domain.ErrCodeValidation)
	// Invalid plan content after a valid selection.
	_, err = uc.UpdateMenuPlan(ctx, managerA, planA.ID, domain.MenuPlanInput{Name: "", PriceCents: 1, DishIDs: []string{dishA.ID}})
	isCode(err, domain.ErrCodeValidation)
	_, err = uc.CreateMenuPlan(ctx, managerA, domain.MenuPlanInput{Name: "", PriceCents: 1, DishIDs: []string{dishA.ID}})
	isCode(err, domain.ErrCodeValidation)
}

func TestCategories_ListAndDelete(t *testing.T) {
	ctx := context.Background()
	uc := newUC()
	c1, err := uc.CreateCategory(ctx, headOffice, "Burgers")
	require.NoError(t, err)
	c2, err := uc.CreateCategory(ctx, headOffice, "Pizzas")
	require.NoError(t, err)
	assert.Equal(t, c1.SortOrder+1, c2.SortOrder)

	list, err := uc.ListCategories(ctx)
	require.NoError(t, err)
	assert.Len(t, list, 2)

	require.NoError(t, uc.DeleteCategory(ctx, headOffice, c1.ID))
	list, err = uc.ListCategories(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "Pizzas", list[0].Name)

	assert.Error(t, uc.DeleteCategory(ctx, headOffice, "missing"))
	_, err = uc.CreateCategory(ctx, headOffice, "  ")
	assert.Error(t, err, "blank name is refused")
}

func TestListByIDs_Bounds(t *testing.T) {
	ctx := context.Background()
	uc := newUC()
	item := mustDish(t, uc, managerA, "Burger")

	empty, err := uc.ListByIDs(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, empty)

	got, err := uc.ListByIDs(ctx, []string{item.ID, "unknown"})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, item.ID, got[0].ID)

	_, err = uc.ListByIDs(ctx, make([]string, MaxIDsPerLookup+1))
	require.Error(t, err)
}

func TestListRestaurantMenuPlans(t *testing.T) {
	ctx := context.Background()
	uc := newUC()
	dish := mustDish(t, uc, managerA, "Burger")
	_, err := uc.CreateMenuPlan(ctx, managerA, planInput("Menu", dish.ID))
	require.NoError(t, err)

	plans, err := uc.ListRestaurantMenuPlans(ctx, strings.ToUpper(restaurantA))
	require.NoError(t, err)
	assert.Len(t, plans, 1)

	other, err := uc.ListRestaurantMenuPlans(ctx, restaurantB)
	require.NoError(t, err)
	assert.Empty(t, other)

	_, err = uc.ListRestaurantMenuPlans(ctx, "")
	assert.Error(t, err)
	_, err = uc.ListRestaurantMenuPlans(ctx, "not-a-uuid")
	assert.Error(t, err)
}

func TestManageMenu_ErrorPaths(t *testing.T) {
	ctx := context.Background()
	uc := newUC()
	item := mustDish(t, uc, managerA, "Burger")

	_, err := uc.ListMyMenu(ctx, customer)
	assert.Error(t, err)
	_, err = uc.UpdateItem(ctx, customer, item.ID, validInput("x"))
	assert.Error(t, err)
	assert.Error(t, uc.DeleteItem(ctx, customer, item.ID))
	_, err = uc.ToggleItemAvailability(ctx, customer, item.ID)
	assert.Error(t, err)

	_, err = uc.UpdateItem(ctx, managerA, "missing", validInput("x"))
	assert.Error(t, err)
	assert.Error(t, uc.DeleteItem(ctx, managerA, "missing"))
	_, err = uc.ToggleItemAvailability(ctx, managerA, "missing")
	assert.Error(t, err)

	_, err = uc.UpdateItem(ctx, managerA, item.ID, domain.MenuItemInput{})
	assert.Error(t, err, "invalid input is refused")
	assert.Error(t, uc.DeleteItem(ctx, managerB, item.ID))
	_, err = uc.CreateItem(ctx, managerA, domain.MenuItemInput{})
	assert.Error(t, err)

	// Admin cannot hide a franchisee's dish.
	_, err = uc.ToggleItemAvailability(ctx, headOffice, item.ID)
	assert.Error(t, err)
}
