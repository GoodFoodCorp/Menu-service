package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"goodfood/menu-service/internal/application"
	"goodfood/menu-service/internal/domain"
)

// In-memory repositories for end-to-end handler tests (router -> use cases).
type memMenu struct {
	domain.MenuRepository
	items map[string]*domain.MenuItem
	order []string
}

func (m *memMenu) put(it *domain.MenuItem) {
	if _, ok := m.items[it.ID]; !ok {
		m.order = append(m.order, it.ID)
	}
	cp := *it
	m.items[it.ID] = &cp
}
func (m *memMenu) all(f func(*domain.MenuItem) bool) []domain.MenuItem {
	out := []domain.MenuItem{}
	for _, id := range m.order {
		if it, ok := m.items[id]; ok && f(it) {
			out = append(out, *it)
		}
	}
	return out
}
func (m *memMenu) ListAvailableByTenant(_ context.Context, t string) ([]domain.MenuItem, error) {
	return m.all(func(i *domain.MenuItem) bool { return i.Available && (i.TenantID == t || i.IsGlobal()) }), nil
}
func (m *memMenu) ListByScope(_ context.Context, s string) ([]domain.MenuItem, error) {
	return m.all(func(i *domain.MenuItem) bool { return i.TenantID == s }), nil
}
func (m *memMenu) ListGlobalWithOverridesFor(_ context.Context, _ string) ([]domain.MenuItem, error) {
	return m.all(func(i *domain.MenuItem) bool { return i.IsGlobal() }), nil
}
func (m *memMenu) GetByID(_ context.Context, id string) (*domain.MenuItem, error) {
	it, ok := m.items[id]
	if !ok {
		return nil, domain.NewNotFoundError("menu item not found")
	}
	cp := *it
	return &cp, nil
}
func (m *memMenu) ListByIDs(_ context.Context, ids []string) ([]domain.MenuItem, error) {
	out := []domain.MenuItem{}
	for _, id := range ids {
		if it, ok := m.items[id]; ok {
			out = append(out, *it)
		}
	}
	return out, nil
}
func (m *memMenu) SearchAvailable(_ context.Context, folded string, _ int) ([]domain.DishMatch, error) {
	out := []domain.DishMatch{}
	for _, it := range m.all(func(i *domain.MenuItem) bool {
		return i.Available && strings.Contains(domain.FoldSearch(i.Name), folded)
	}) {
		out = append(out, domain.DishMatch{Item: it, HiddenIn: []string{"r1"}})
	}
	return out, nil
}
func (m *memMenu) Create(_ context.Context, it *domain.MenuItem) error { m.put(it); return nil }
func (m *memMenu) Update(_ context.Context, it *domain.MenuItem) error { m.put(it); return nil }
func (m *memMenu) Delete(_ context.Context, id string) error           { delete(m.items, id); return nil }
func (m *memMenu) MaxSortOrder(context.Context, string) (int, error)   { return len(m.items), nil }
func (m *memMenu) ToggleTenantOverride(context.Context, string, string) (bool, error) {
	return true, nil
}

type memPlans struct {
	domain.MenuPlanRepository
	plans map[string]*domain.MenuPlan
}

func (m *memPlans) list(f func(*domain.MenuPlan) bool) []domain.MenuPlan {
	out := []domain.MenuPlan{}
	for _, p := range m.plans {
		if f(p) {
			out = append(out, *p)
		}
	}
	return out
}
func (m *memPlans) ListAvailableByTenant(_ context.Context, t string) ([]domain.MenuPlan, error) {
	return m.list(func(p *domain.MenuPlan) bool { return p.Available && (p.TenantID == t || p.IsGlobal()) }), nil
}
func (m *memPlans) ListByScope(_ context.Context, s string) ([]domain.MenuPlan, error) {
	return m.list(func(p *domain.MenuPlan) bool { return p.TenantID == s }), nil
}
func (m *memPlans) ListGlobalWithOverridesFor(context.Context, string) ([]domain.MenuPlan, error) {
	return m.list(func(p *domain.MenuPlan) bool { return p.IsGlobal() }), nil
}
func (m *memPlans) GetByID(_ context.Context, id string) (*domain.MenuPlan, error) {
	p, ok := m.plans[id]
	if !ok {
		return nil, domain.NewNotFoundError("menu not found")
	}
	cp := *p
	return &cp, nil
}
func (m *memPlans) Create(_ context.Context, p *domain.MenuPlan) error {
	cp := *p
	m.plans[p.ID] = &cp
	return nil
}
func (m *memPlans) Update(_ context.Context, p *domain.MenuPlan) error {
	cp := *p
	m.plans[p.ID] = &cp
	return nil
}
func (m *memPlans) Delete(_ context.Context, id string) error {
	delete(m.plans, id)
	return nil
}
func (m *memPlans) MaxSortOrder(context.Context, string) (int, error) { return len(m.plans), nil }
func (m *memPlans) ToggleTenantOverride(context.Context, string, string) (bool, error) {
	return true, nil
}

type memCats struct {
	domain.CategoryRepository
	cats []domain.Category
}

func (m *memCats) List(context.Context) ([]domain.Category, error) { return m.cats, nil }
func (m *memCats) Create(_ context.Context, c *domain.Category) error {
	m.cats = append(m.cats, *c)
	return nil
}
func (m *memCats) Delete(_ context.Context, id string) error {
	for i, c := range m.cats {
		if c.ID == id {
			m.cats = append(m.cats[:i], m.cats[i+1:]...)
			return nil
		}
	}
	return domain.NewNotFoundError("category not found")
}
func (m *memCats) MaxSortOrder(context.Context) (int, error) { return len(m.cats), nil }

type recipesStub struct {
	domain.RecipeRepository
	usage map[string][]string
}

func (r recipesStub) DishesUsingStockItems(context.Context, string, []string) (map[string][]string, error) {
	return r.usage, nil
}
func (r recipesStub) Lookup(context.Context, string, []string) (map[string][]domain.RecipeLine, error) {
	return map[string][]domain.RecipeLine{}, nil
}

func fullRouter() http.Handler {
	uc := application.NewUseCases(
		&memMenu{items: map[string]*domain.MenuItem{}},
		&memPlans{plans: map[string]*domain.MenuPlan{}},
		&memCats{},
		recipesStub{usage: map[string][]string{stockFlour: {"Burger"}}},
	)
	return NewRouter(NewMenuHandler(uc), JWTConfig{Secret: testJWTSecret, Issuer: "goodfood-auth", Audience: "goodfood-api"},
		testServiceKey, zerolog.Nop(), func(context.Context) error { return nil })
}

func bearer(t *testing.T, role string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token(t, role)}
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &v), rec.Body.String())
	return v
}

func TestDishes_CRUDThroughHTTP(t *testing.T) {
	h := fullRouter()
	mgr := bearer(t, "manager")

	create := do(h, http.MethodPost, "/api/menu/", `{"name":"Burger","category":"Burgers","price_cents":900,"allergens":["lait"],"ingredients":["pain"]}`, mgr)
	require.Equal(t, http.StatusCreated, create.Code, create.Body.String())
	dish := decode[map[string]any](t, create)
	id := dish["id"].(string)
	assert.Equal(t, restaurantA, dish["restaurant_id"])
	assert.Equal(t, true, dish["available"], "available defaults to true")
	assert.Equal(t, []any{"lait"}, dish["allergens"])

	mine := do(h, http.MethodGet, "/api/menu/manage", "", mgr)
	require.Equal(t, http.StatusOK, mine.Code)
	assert.Len(t, decode[[]map[string]any](t, mine), 1)

	upd := do(h, http.MethodPatch, "/api/menu/"+id, `{"name":"Cheese","category":"Burgers","price_cents":1000,"available":false}`, mgr)
	require.Equal(t, http.StatusOK, upd.Code, upd.Body.String())
	assert.Equal(t, "Cheese", decode[map[string]any](t, upd)["name"])

	toggle := do(h, http.MethodPatch, "/api/menu/"+id+"/toggle", "", mgr)
	require.Equal(t, http.StatusOK, toggle.Code)
	assert.Equal(t, true, decode[map[string]any](t, toggle)["available"])

	pub := do(h, http.MethodGet, "/api/menu/?restaurantId="+restaurantA, "", nil)
	require.Equal(t, http.StatusOK, pub.Code)
	assert.Len(t, decode[[]map[string]any](t, pub), 1)
	assert.NotEmpty(t, pub.Header().Get("ETag"))

	byIDs := do(h, http.MethodGet, "/api/menu/by-ids?ids="+id+",unknown", "", nil)
	require.Equal(t, http.StatusOK, byIDs.Code)
	assert.Len(t, decode[[]map[string]any](t, byIDs), 1)
	assert.Equal(t, "[]\n", do(h, http.MethodGet, "/api/menu/by-ids", "", nil).Body.String())

	search := do(h, http.MethodGet, "/api/menu/search?q=CHEESE", "", nil)
	require.Equal(t, http.StatusOK, search.Code)
	found := decode[[]map[string]any](t, search)
	require.Len(t, found, 1)
	assert.Equal(t, []any{"r1"}, found[0]["hidden_in"])

	del := do(h, http.MethodDelete, "/api/menu/"+id, "", mgr)
	assert.Equal(t, http.StatusNoContent, del.Code)
	assert.Equal(t, http.StatusNotFound, do(h, http.MethodDelete, "/api/menu/"+id, "", mgr).Code)
}

func TestDishes_ErrorMapping(t *testing.T) {
	h := fullRouter()
	mgr := bearer(t, "manager")
	cases := []struct {
		name, method, path, body string
		headers                  map[string]string
		want                     int
	}{
		{"public without restaurant", http.MethodGet, "/api/menu/", "", nil, 400},
		{"public bad uuid", http.MethodGet, "/api/menu/?restaurantId=x", "", nil, 400},
		{"search too short", http.MethodGet, "/api/menu/search?q=a", "", nil, 400},
		{"by-ids too many", http.MethodGet, "/api/menu/by-ids?ids=" + strings.Repeat("a,", 150), "", nil, 400},
		{"create bad json", http.MethodPost, "/api/menu/", "{", mgr, 400},
		{"create invalid", http.MethodPost, "/api/menu/", `{"name":""}`, mgr, 400},
		{"create as customer", http.MethodPost, "/api/menu/", `{"name":"a"}`, bearer(t, "user"), 403},
		{"update bad json", http.MethodPatch, "/api/menu/x", "{", mgr, 400},
		{"update unknown", http.MethodPatch, "/api/menu/x", `{"name":"a","category":"b","price_cents":1}`, mgr, 404},
		{"toggle unknown", http.MethodPatch, "/api/menu/x/toggle", "", mgr, 404},
		{"manage without token", http.MethodGet, "/api/menu/manage", "", nil, 401},
		{"manage as customer", http.MethodGet, "/api/menu/manage", "", bearer(t, "user"), 403},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := do(h, c.method, c.path, c.body, c.headers)
			assert.Equal(t, c.want, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), `"error"`)
		})
	}
}

func TestPlans_CRUDThroughHTTP(t *testing.T) {
	h := fullRouter()
	mgr := bearer(t, "manager")
	dish := decode[map[string]any](t, do(h, http.MethodPost, "/api/menu/", `{"name":"Burger","category":"B","price_cents":900}`, mgr))["id"].(string)

	create := do(h, http.MethodPost, "/api/menu-plans/", `{"name":"Menu","price_cents":1500,"dish_ids":["`+dish+`"]}`, mgr)
	require.Equal(t, http.StatusCreated, create.Code, create.Body.String())
	id := decode[map[string]any](t, create)["id"].(string)

	upd := do(h, http.MethodPatch, "/api/menu-plans/"+id, `{"name":"Menu XL","price_cents":1700,"dish_ids":["`+dish+`"]}`, mgr)
	require.Equal(t, http.StatusOK, upd.Code, upd.Body.String())
	assert.Equal(t, "Menu XL", decode[map[string]any](t, upd)["name"])

	tg := do(h, http.MethodPatch, "/api/menu-plans/"+id+"/toggle", "", mgr)
	require.Equal(t, http.StatusOK, tg.Code)
	assert.Equal(t, false, decode[map[string]any](t, tg)["available"])

	manage := do(h, http.MethodGet, "/api/menu-plans/manage", "", mgr)
	require.Equal(t, http.StatusOK, manage.Code)
	assert.Len(t, decode[[]map[string]any](t, manage), 1)

	tg = do(h, http.MethodPatch, "/api/menu-plans/"+id+"/toggle", "", mgr)
	require.Equal(t, http.StatusOK, tg.Code)
	pub := do(h, http.MethodGet, "/api/menu-plans/?restaurantId="+restaurantA, "", nil)
	require.Equal(t, http.StatusOK, pub.Code)
	assert.Len(t, decode[[]map[string]any](t, pub), 1)
	assert.Equal(t, http.StatusBadRequest, do(h, http.MethodGet, "/api/menu-plans/", "", nil).Code)

	assert.Equal(t, http.StatusNoContent, do(h, http.MethodDelete, "/api/menu-plans/"+id, "", mgr).Code)
	assert.Equal(t, http.StatusNotFound, do(h, http.MethodDelete, "/api/menu-plans/"+id, "", mgr).Code)
}

func TestPlans_ErrorMapping(t *testing.T) {
	h := fullRouter()
	mgr := bearer(t, "manager")
	assert.Equal(t, http.StatusBadRequest, do(h, http.MethodPost, "/api/menu-plans/", "{", mgr).Code)
	assert.Equal(t, http.StatusBadRequest, do(h, http.MethodPost, "/api/menu-plans/", `{"name":"x","price_cents":1,"dish_ids":["nope"]}`, mgr).Code)
	assert.Equal(t, http.StatusBadRequest, do(h, http.MethodPatch, "/api/menu-plans/x", "{", mgr).Code)
	assert.Equal(t, http.StatusNotFound, do(h, http.MethodPatch, "/api/menu-plans/x", `{"name":"x"}`, mgr).Code)
	assert.Equal(t, http.StatusNotFound, do(h, http.MethodPatch, "/api/menu-plans/x/toggle", "", mgr).Code)
	assert.Equal(t, http.StatusForbidden, do(h, http.MethodGet, "/api/menu-plans/manage", "", bearer(t, "user")).Code)
	assert.Equal(t, http.StatusUnauthorized, do(h, http.MethodPost, "/api/menu-plans/", "{}", nil).Code)
}

func TestCategories_ThroughHTTP(t *testing.T) {
	h := fullRouter()
	admin := bearer(t, "admin")

	create := do(h, http.MethodPost, "/api/menu-categories/", `{"name":"Burgers"}`, admin)
	require.Equal(t, http.StatusCreated, create.Code, create.Body.String())
	id := decode[map[string]any](t, create)["id"].(string)

	list := do(h, http.MethodGet, "/api/menu-categories/", "", nil)
	require.Equal(t, http.StatusOK, list.Code)
	cats := decode[[]map[string]any](t, list)
	require.Len(t, cats, 1)
	assert.Equal(t, "Burgers", cats[0]["name"])

	assert.Equal(t, http.StatusForbidden, do(h, http.MethodPost, "/api/menu-categories/", `{"name":"x"}`, bearer(t, "manager")).Code)
	assert.Equal(t, http.StatusBadRequest, do(h, http.MethodPost, "/api/menu-categories/", "{", admin).Code)
	assert.Equal(t, http.StatusBadRequest, do(h, http.MethodPost, "/api/menu-categories/", `{"name":" "}`, admin).Code)
	assert.Equal(t, http.StatusForbidden, do(h, http.MethodDelete, "/api/menu-categories/"+id, "", bearer(t, "manager")).Code)
	assert.Equal(t, http.StatusNoContent, do(h, http.MethodDelete, "/api/menu-categories/"+id, "", admin).Code)
	assert.Equal(t, http.StatusNotFound, do(h, http.MethodDelete, "/api/menu-categories/"+id, "", admin).Code)
}

func TestInternalUsageAndLookupValidation(t *testing.T) {
	h := fullRouter()
	key := map[string]string{"X-Service-Key": testServiceKey}

	ok := do(h, http.MethodPost, "/internal/recipes/usage", `{"restaurant_id":"`+restaurantA+`","stock_item_ids":["`+stockFlour+`"]}`, key)
	require.Equal(t, http.StatusOK, ok.Code, ok.Body.String())
	usage := decode[map[string]map[string][]string](t, ok)
	assert.Equal(t, []string{"Burger"}, usage["usage"][stockFlour])

	assert.Equal(t, http.StatusUnauthorized, do(h, http.MethodPost, "/internal/recipes/usage", `{}`, nil).Code)
	assert.Equal(t, http.StatusBadRequest, do(h, http.MethodPost, "/internal/recipes/usage", `{}`, key).Code)
	assert.Equal(t, http.StatusBadRequest, do(h, http.MethodPost, "/internal/recipes/usage", `{"x":1}`, key).Code)
	tooMany := `{"restaurant_id":"` + restaurantA + `","stock_item_ids":["` + strings.Repeat(stockFlour+`","`, maxLookupItemIDs) + `x"]}`
	assert.Equal(t, http.StatusBadRequest, do(h, http.MethodPost, "/internal/recipes/usage", tooMany, key).Code)
	assert.Equal(t, http.StatusBadRequest, do(h, http.MethodPost, "/internal/recipes/usage", `{"restaurant_id":"bad","stock_item_ids":[]}`, key).Code)

	tooManyLookup := `{"restaurant_id":"` + restaurantA + `","menu_item_ids":["` + strings.Repeat(stockFlour+`","`, maxLookupItemIDs) + `x"]}`
	assert.Equal(t, http.StatusBadRequest, do(h, http.MethodPost, "/internal/recipes/lookup", tooManyLookup, key).Code)
	assert.Equal(t, http.StatusBadRequest, do(h, http.MethodPost, "/internal/recipes/lookup", `{}`, key).Code)
}

func TestRouter_HealthReadyDocs(t *testing.T) {
	h := fullRouter()
	assert.Equal(t, http.StatusOK, do(h, http.MethodGet, "/healthz", "", nil).Code)
	ready := do(h, http.MethodGet, "/readyz", "", nil)
	assert.Equal(t, http.StatusOK, ready.Code)
	assert.Contains(t, ready.Body.String(), "ready")

	spec := do(h, http.MethodGet, "/docs/openapi.yaml", "", nil)
	assert.Equal(t, http.StatusOK, spec.Code)
	assert.Equal(t, "application/yaml", spec.Header().Get("Content-Type"))
	assert.NotEmpty(t, spec.Body.Bytes())
	docs := do(h, http.MethodGet, "/docs", "", nil)
	assert.Equal(t, "text/html", docs.Header().Get("Content-Type"))
	assert.Contains(t, docs.Body.String(), "/docs/openapi.yaml")

	down := NewRouter(NewMenuHandler(nil), JWTConfig{}, "k", zerolog.Nop(), func(context.Context) error { return errors.New("down") })
	rec := do(down, http.MethodGet, "/readyz", "", nil)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Contains(t, rec.Body.String(), "db unavailable")
}

func TestRequestID_GeneratedAndPropagated(t *testing.T) {
	h := fullRouter()
	rec := do(h, http.MethodGet, "/healthz", "", nil)
	assert.NotEmpty(t, rec.Header().Get("X-Request-ID"))
	rec = do(h, http.MethodGet, "/healthz", "", map[string]string{"X-Request-ID": "abc"})
	assert.Equal(t, "abc", rec.Header().Get("X-Request-ID"))

	bad := do(h, http.MethodGet, "/api/menu/manage", "", map[string]string{"X-Request-ID": "rid-1"})
	assert.Contains(t, bad.Body.String(), `"request_id":"rid-1"`)
}

func TestAuth_TokenSources(t *testing.T) {
	h := fullRouter()

	// Cookie fallback.
	req := httptest.NewRequest(http.MethodGet, "/api/menu/manage", nil)
	req.AddCookie(&http.Cookie{Name: "auth_token", Value: token(t, "manager")})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	// Garbage bearer.
	assert.Equal(t, http.StatusUnauthorized, do(h, http.MethodGet, "/api/menu/manage", "", map[string]string{"Authorization": "Bearer junk"}).Code)

	// Valid token without subject.
	noSub, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"typ": "access", "iss": "goodfood-auth", "aud": "goodfood-api", "exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString([]byte(testJWTSecret))
	require.NoError(t, err)
	rec = do(h, http.MethodGet, "/api/menu/manage", "", map[string]string{"Authorization": "Bearer " + noSub})
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "no subject")
}

func TestLogger_RecordsStatus(t *testing.T) {
	var sb strings.Builder
	log := zerolog.New(&sb)
	h := Logger(log)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
	assert.Equal(t, http.StatusTeapot, rec.Code)
	assert.Contains(t, sb.String(), `"status":418`)
	assert.Contains(t, sb.String(), `"path":"/x"`)
}

func TestWriteDomainError_UnknownErrors(t *testing.T) {
	rec := httptest.NewRecorder()
	writeDomainError(rec, httptest.NewRequest(http.MethodGet, "/", nil), errors.New("boom"))
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.NotContains(t, rec.Body.String(), "boom", "internal details must not leak")

	rec = httptest.NewRecorder()
	writeDomainError(rec, httptest.NewRequest(http.MethodGet, "/", nil), &domain.Error{Code: "WEIRD", Message: "m"})
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestToInput_DefaultsAndExplicitAvailability(t *testing.T) {
	no := false
	assert.True(t, menuItemRequest{}.toInput().Available)
	assert.False(t, menuItemRequest{Available: &no}.toInput().Available)
	assert.True(t, menuPlanRequest{}.toInput().Available)
	assert.False(t, menuPlanRequest{Available: &no}.toInput().Available)
	assert.Equal(t, []string{}, allergensOrEmpty(nil))
	assert.Equal(t, []string{"lait"}, allergensOrEmpty([]string{"lait"}))
}
