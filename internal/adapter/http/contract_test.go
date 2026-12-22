package http

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"goodfood/menu-service/internal/application"
	"goodfood/menu-service/internal/domain"
)

// Provider side of the order-service -> menu-service contract.
//
// testdata/order-menu.contract.json is a copy of contracts/order-menu/ at the
// root of the workspace; order-service plays the same file against its client
// (internal/adapter/menuclient/contract_test.go). Here each request of the
// contract is replayed against the real router and handlers, and the response
// must keep the status and every field (name and JSON type) the consumer reads.
// Extra fields are allowed: the consumer ignores them.

type providerContract struct {
	IDs          map[string]string     `json:"ids"`
	Interactions []providerInteraction `json:"interactions"`
}

type providerInteraction struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	Request struct {
		Method  string            `json:"method"`
		Path    string            `json:"path"`
		Query   map[string]string `json:"query"`
		Headers map[string]string `json:"headers"`
		Body    json.RawMessage   `json:"body"`
	} `json:"request"`
	Response struct {
		Status int             `json:"status"`
		Body   json.RawMessage `json:"body"`
	} `json:"response"`
}

// The states the contract may ask for. All are set up by contractRouter: a new
// state in the contract must be added here and in the fixture, or the test fails.
var providerStates = map[string]bool{
	"the restaurant sells one available dish":                      true,
	"the restaurant sells one available formule made of that dish": true,
	"the dish has a recipe using one stock item":                   true,
	"any": true,
}

type contractMenuRepo struct {
	domain.MenuRepository
	tenant string
	items  []domain.MenuItem
}

func (r contractMenuRepo) ListAvailableByTenant(_ context.Context, tenantID string) ([]domain.MenuItem, error) {
	if tenantID == r.tenant {
		return r.items, nil
	}
	return nil, nil
}

type contractPlanRepo struct {
	domain.MenuPlanRepository
	tenant string
	plans  []domain.MenuPlan
}

func (r contractPlanRepo) ListAvailableByTenant(_ context.Context, tenantID string) ([]domain.MenuPlan, error) {
	if tenantID == r.tenant {
		return r.plans, nil
	}
	return nil, nil
}

func contractRouter(c providerContract) http.Handler {
	restaurant, dish, formule, stock := c.IDs["restaurant"], c.IDs["dish"], c.IDs["formule"], c.IDs["stockItem"]

	menu := contractMenuRepo{tenant: restaurant, items: []domain.MenuItem{
		{ID: dish, TenantID: restaurant, Name: "Burger Deluxe", PriceCents: 1299, Available: true},
	}}
	plans := contractPlanRepo{tenant: restaurant, plans: []domain.MenuPlan{
		{ID: formule, TenantID: restaurant, Name: "Formule Burger", PriceCents: 1899, Available: true, DishIDs: []string{dish}},
	}}
	recipes := &fakeRecipeRepo{data: map[string][]domain.RecipeLine{
		restaurant + "/" + dish: {{StockItemID: stock, StockItemName: "Steak", Unit: "kg", Quantity: 0.25}},
	}}

	uc := application.NewUseCases(menu, plans, nil, recipes)
	return NewRouter(NewMenuHandler(uc), JWTConfig{Secret: testJWTSecret, Issuer: "goodfood-auth", Audience: "goodfood-api"},
		testServiceKey, zerolog.Nop(), func(context.Context) error { return nil })
}

func loadProviderContract(t *testing.T) providerContract {
	t.Helper()
	raw, err := os.ReadFile("testdata/order-menu.contract.json")
	if err != nil {
		t.Fatal(err)
	}
	var c providerContract
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatalf("contract is not valid JSON: %v", err)
	}
	return c
}

func TestContract_OrderServiceInteractionsHold(t *testing.T) {
	c := loadProviderContract(t)
	router := contractRouter(c)

	for _, in := range c.Interactions {
		t.Run(in.Name, func(t *testing.T) {
			if !providerStates[in.State] {
				t.Fatalf("unknown provider state %q: add it to providerStates and to contractRouter", in.State)
			}

			target := in.Request.Path
			if len(in.Request.Query) > 0 {
				q := url.Values{}
				for k, v := range in.Request.Query {
					q.Set(k, v)
				}
				target += "?" + q.Encode()
			}
			req := httptest.NewRequest(in.Request.Method, target, bytes.NewReader(in.Request.Body))
			req.Header.Set("Content-Type", "application/json")
			for k, v := range in.Request.Headers {
				req.Header.Set(k, strings.ReplaceAll(v, "${SERVICE_KEY}", testServiceKey))
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != in.Response.Status {
				t.Fatalf("status = %d, contract says %d; body: %s", rec.Code, in.Response.Status, rec.Body)
			}
			var want, got any
			if err := json.Unmarshal(in.Response.Body, &want); err != nil {
				t.Fatalf("contract body: %v", err)
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("response is not JSON: %q", rec.Body.String())
			}
			if problems := shapeProblems("$", want, got); len(problems) > 0 {
				t.Errorf("response breaks the contract:\n  %s\nbody: %s", strings.Join(problems, "\n  "), rec.Body)
			}
		})
	}
}

// shapeProblems lists what `got` lacks compared to `want`: a missing key or a
// value of another JSON type. Arrays are compared element by element against
// the first example; extra keys are ignored.
func shapeProblems(path string, want, got any) []string {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return []string{fmt.Sprintf("%s: expected an object, got %s", path, jsonType(got))}
		}
		keys := make([]string, 0, len(w))
		for k := range w {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var out []string
		for _, k := range keys {
			gv, present := g[k]
			if !present {
				out = append(out, fmt.Sprintf("%s.%s: missing", path, k))
				continue
			}
			out = append(out, shapeProblems(path+"."+k, w[k], gv)...)
		}
		return out
	case []any:
		g, ok := got.([]any)
		if !ok {
			return []string{fmt.Sprintf("%s: expected an array, got %s", path, jsonType(got))}
		}
		if len(w) == 0 {
			return nil
		}
		if len(g) == 0 {
			return []string{fmt.Sprintf("%s: empty array, the contract expects at least one element", path)}
		}
		var out []string
		for i, el := range g {
			out = append(out, shapeProblems(fmt.Sprintf("%s[%d]", path, i), w[0], el)...)
		}
		return out
	default:
		if reflect.TypeOf(want) != reflect.TypeOf(got) {
			return []string{fmt.Sprintf("%s: expected %s, got %s", path, jsonType(want), jsonType(got))}
		}
		return nil
	}
}

func jsonType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case float64:
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return fmt.Sprintf("%T", v)
}

// The checker itself must catch a broken response, or the contract proves nothing.
func TestContract_ShapeCheckerDetectsBreakingChanges(t *testing.T) {
	want := map[string]any{"items": []any{map[string]any{"id": "x", "price_cents": 1.0, "available": true}}}
	cases := map[string]struct {
		got     any
		problem string
	}{
		"field renamed":       {map[string]any{"items": []any{map[string]any{"id": "x", "price": 1.0, "available": true}}}, "price_cents: missing"},
		"type changed":        {map[string]any{"items": []any{map[string]any{"id": "x", "price_cents": "12.99", "available": true}}}, "price_cents: expected number"},
		"array became object": {map[string]any{"items": map[string]any{}}, "expected an array"},
		"empty array":         {map[string]any{"items": []any{}}, "empty array"},
		"one bad element":     {map[string]any{"items": []any{map[string]any{"id": "x", "price_cents": 1.0, "available": true}, map[string]any{"id": "y"}}}, "items[1].price_cents: missing"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			problems := strings.Join(shapeProblems("$", want, c.got), "\n")
			if !strings.Contains(problems, c.problem) {
				t.Errorf("problems = %q, want one containing %q", problems, c.problem)
			}
		})
	}

	extra := map[string]any{"items": []any{map[string]any{"id": "x", "price_cents": 1.0, "available": true, "emoji": "🍔"}}}
	if p := shapeProblems("$", want, extra); len(p) != 0 {
		t.Errorf("extra fields must be allowed, got %v", p)
	}
}
