package domain

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestErrors_CodesAndMessage(t *testing.T) {
	cases := map[ErrorCode]*Error{
		ErrCodeValidation: NewValidationError("bad"),
		ErrCodeNotFound:   NewNotFoundError("bad"),
		ErrCodeForbidden:  NewForbiddenError("bad"),
	}
	for code, err := range cases {
		assert.Equal(t, code, err.Code)
		assert.Equal(t, string(code)+": bad", err.Error())
		var target *Error
		assert.True(t, errors.As(error(err), &target))
	}
}

func TestCleanAllergens(t *testing.T) {
	out, err := CleanAllergens([]string{" Lait ", "gluten", "LAIT", "", "oeufs"})
	require.NoError(t, err)
	assert.Equal(t, []string{"gluten", "lait", "oeufs"}, out)

	out, err = CleanAllergens(nil)
	require.NoError(t, err)
	assert.Empty(t, out)
	assert.NotNil(t, out)

	_, err = CleanAllergens([]string{"gluten", "chocolat"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown allergen: chocolat")
}

func TestNewCategory(t *testing.T) {
	c, err := NewCategory("  Burgers ", 3)
	require.NoError(t, err)
	assert.Equal(t, "Burgers", c.Name)
	assert.Equal(t, 3, c.SortOrder)
	assert.NotEmpty(t, c.ID)

	_, err = NewCategory("   ", 1)
	require.Error(t, err)
}

func validItem() MenuItemInput {
	return MenuItemInput{Name: " Burger ", Description: " bon ", Category: " Burgers ", PriceCents: 900,
		Available: true, Ingredients: []string{" pain ", "", "steak"}, Allergens: []string{"lait", "gluten"}}
}

func TestNewMenuItem_NormalisesInput(t *testing.T) {
	m, err := NewMenuItem("tenant", validItem(), 4)
	require.NoError(t, err)
	assert.Equal(t, "Burger", m.Name)
	assert.Equal(t, "bon", m.Description)
	assert.Equal(t, "Burgers", m.Category)
	assert.Equal(t, "🍽️", m.Emoji)
	assert.Equal(t, []string{"pain", "steak"}, m.Ingredients)
	assert.Equal(t, []string{"gluten", "lait"}, m.Allergens)
	assert.Equal(t, 4, m.SortOrder)
	assert.True(t, m.IsOwnedBy("tenant"))
	assert.False(t, m.IsGlobal())

	g, err := NewMenuItem("", validItem(), 1)
	require.NoError(t, err)
	assert.True(t, g.IsGlobal())
}

func TestMenuItemInput_Validation(t *testing.T) {
	tests := map[string]func(*MenuItemInput){
		"name":       func(in *MenuItemInput) { in.Name = " " },
		"category":   func(in *MenuItemInput) { in.Category = "" },
		"price":      func(in *MenuItemInput) { in.PriceCents = 0 },
		"long name":  func(in *MenuItemInput) { in.Name = strings.Repeat("é", 121) },
		"long desc":  func(in *MenuItemInput) { in.Description = strings.Repeat("a", 1001) },
		"allergen":   func(in *MenuItemInput) { in.Allergens = []string{"nope"} },
		"svg image":  func(in *MenuItemInput) { in.ImageDataURL = "data:image/svg+xml;base64,AAAA" },
		"huge image": func(in *MenuItemInput) { in.ImageDataURL = "data:image/png;base64," + strings.Repeat("A", 4_000_000) },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			in := validItem()
			mutate(&in)
			_, err := NewMenuItem("t", in, 1)
			require.Error(t, err)
			var de *Error
			require.True(t, errors.As(err, &de))
			assert.Equal(t, ErrCodeValidation, de.Code)
		})
	}
	// Limits are inclusive.
	in := validItem()
	in.Name = strings.Repeat("é", 120)
	in.ImageDataURL = "data:image/webp;base64,AAAA"
	_, err := NewMenuItem("t", in, 1)
	assert.NoError(t, err)
}

func TestMenuItem_ApplyUpdate(t *testing.T) {
	m, err := NewMenuItem("t", validItem(), 1)
	require.NoError(t, err)

	in := validItem()
	in.Name = "Cheese"
	in.Emoji = "🍔"
	in.Available = false
	require.NoError(t, m.ApplyUpdate(in))
	assert.Equal(t, "Cheese", m.Name)
	assert.Equal(t, "🍔", m.Emoji)
	assert.False(t, m.Available)

	in.Emoji = ""
	in.Name = "Cheese 2"
	require.NoError(t, m.ApplyUpdate(in))
	assert.Equal(t, "🍔", m.Emoji, "empty emoji keeps the previous one")

	in.PriceCents = -1
	require.Error(t, m.ApplyUpdate(in))
	assert.Equal(t, "Cheese 2", m.Name, "a rejected update must not mutate the item")
}

func validPlan() MenuPlanInput {
	return MenuPlanInput{Name: " Menu Burger ", Description: "x", PriceCents: 1500, Available: true, DishIDs: []string{" a ", "", "b"}}
}

func TestNewMenuPlan(t *testing.T) {
	p, err := NewMenuPlan("t", validPlan(), 2)
	require.NoError(t, err)
	assert.Equal(t, "Menu Burger", p.Name)
	assert.Equal(t, []string{"a", "b"}, p.DishIDs)
	assert.Equal(t, "🍽️", p.Emoji)
	assert.True(t, p.IsOwnedBy("t"))
	assert.False(t, p.IsGlobal())

	g, err := NewMenuPlan("", validPlan(), 1)
	require.NoError(t, err)
	assert.True(t, g.IsGlobal())
}

func TestMenuPlanInput_Validation(t *testing.T) {
	tests := map[string]func(*MenuPlanInput){
		"name":   func(in *MenuPlanInput) { in.Name = "" },
		"price":  func(in *MenuPlanInput) { in.PriceCents = 0 },
		"dishes": func(in *MenuPlanInput) { in.DishIDs = []string{" ", ""} },
		"long":   func(in *MenuPlanInput) { in.Name = strings.Repeat("a", 121) },
		"image":  func(in *MenuPlanInput) { in.ImageDataURL = "http://x/y.png" },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			in := validPlan()
			mutate(&in)
			_, err := NewMenuPlan("t", in, 1)
			require.Error(t, err)
		})
	}
}

func TestMenuPlan_ApplyUpdate(t *testing.T) {
	p, err := NewMenuPlan("t", validPlan(), 1)
	require.NoError(t, err)
	in := validPlan()
	in.Name = "Nouveau"
	in.Emoji = "🍟"
	in.Available = false
	in.DishIDs = []string{"z"}
	require.NoError(t, p.ApplyUpdate(in))
	assert.Equal(t, "Nouveau", p.Name)
	assert.Equal(t, "🍟", p.Emoji)
	assert.Equal(t, []string{"z"}, p.DishIDs)
	assert.False(t, p.Available)

	in.Emoji = ""
	require.NoError(t, p.ApplyUpdate(in))
	assert.Equal(t, "🍟", p.Emoji)

	in.PriceCents = 0
	require.Error(t, p.ApplyUpdate(in))
}

func TestNormalizeUUID(t *testing.T) {
	id, err := NormalizeUUID("f", "AAAAAAAA-AAAA-AAAA-AAAA-AAAAAAAAAAAA")
	require.NoError(t, err)
	assert.Equal(t, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", id)

	_, err = NormalizeUUID("restaurantId", "nope")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "restaurantId must be a valid UUID")
}

func TestSumRecipes_MergesSameStockItem(t *testing.T) {
	a := []RecipeLine{{StockItemID: "1", Quantity: 0.1}, {StockItemID: "2", Quantity: 1}}
	b := []RecipeLine{{StockItemID: "1", Quantity: 0.2}, {StockItemID: "3", Quantity: 5}}
	out := SumRecipes(a, b)
	require.Len(t, out, 3)
	assert.Equal(t, 0.3, out[0].Quantity)
	assert.Equal(t, "2", out[1].StockItemID)
	assert.Equal(t, "3", out[2].StockItemID)
	assert.Nil(t, SumRecipes())
}

func TestRoundQuantity(t *testing.T) {
	assert.Equal(t, 1.235, RoundQuantity(1.2349999))
	assert.Equal(t, 0.0, RoundQuantity(0.0004))
}

func TestValidateRecipe(t *testing.T) {
	const id1 = "11111111-1111-1111-1111-111111111111"
	const id2 = "22222222-2222-2222-2222-222222222222"

	require.NoError(t, ValidateRecipe(nil))

	lines := []RecipeLine{{StockItemID: strings.ToUpper(id1), Quantity: 1}, {StockItemID: id2, Quantity: 2}}
	require.NoError(t, ValidateRecipe(lines))
	assert.Equal(t, id1, lines[0].StockItemID, "ids are normalised in place")

	many := make([]RecipeLine, MaxRecipeLines+1)
	bad := map[string][]RecipeLine{
		"too many":  many,
		"empty id":  {{Quantity: 1}},
		"bad uuid":  {{StockItemID: "x", Quantity: 1}},
		"zero":      {{StockItemID: id1, Quantity: 0}},
		"negative":  {{StockItemID: id1, Quantity: -1}},
		"nan":       {{StockItemID: id1, Quantity: math.NaN()}},
		"inf":       {{StockItemID: id1, Quantity: math.Inf(1)}},
		"too big":   {{StockItemID: id1, Quantity: MaxRecipeQuantity * 2}},
		"duplicate": {{StockItemID: id1, Quantity: 1}, {StockItemID: strings.ToUpper(id1), Quantity: 1}},
	}
	for name, l := range bad {
		t.Run(name, func(t *testing.T) {
			require.Error(t, ValidateRecipe(l))
		})
	}
}

func TestFoldSearchAndSQL(t *testing.T) {
	assert.Equal(t, "creme brulee", FoldSearch("  Crème Brûlée "))
	assert.Equal(t, "ananas", FoldSearch("ANANAS"))
	sql := FoldSQL("name")
	assert.True(t, strings.HasPrefix(sql, "translate(lower(name), '"))
	assert.Contains(t, sql, accented)
	assert.Contains(t, sql, plain)
	assert.Equal(t, len([]rune(accented)), len([]rune(plain)))
}
