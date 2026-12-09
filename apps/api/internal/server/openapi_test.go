package server

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"matchpoint/apps/api/internal/httpx"
)

// Every route the specification requires exists with the right protection.
func TestRequiredRoutes(t *testing.T) {
	required := strings.Fields(`
		POST:/api/v1/auth/register POST:/api/v1/auth/login POST:/api/v1/auth/refresh POST:/api/v1/auth/logout GET:/api/v1/auth/me
		GET:/api/v1/accounts GET:/api/v1/accounts/{accountId} GET:/api/v1/accounts/{accountId}/balances
		GET:/api/v1/accounts/{accountId}/ledger GET:/api/v1/accounts/{accountId}/positions
		GET:/api/v1/instruments GET:/api/v1/instruments/{symbol} GET:/api/v1/instruments/{symbol}/orderbook
		POST:/api/v1/orders GET:/api/v1/orders GET:/api/v1/orders/{orderId} POST:/api/v1/orders/{orderId}/cancel
		GET:/api/v1/trades GET:/api/v1/trades/{tradeId}
		GET:/api/v1/portfolio GET:/api/v1/portfolio/summary GET:/api/v1/portfolio/performance
		GET:/api/v1/admin/engine/status GET:/api/v1/admin/engine/metrics GET:/api/v1/admin/engine/recovery`)
	byKey := map[string]httpx.Route{}
	for _, route := range Routes() {
		byKey[route.Method+":"+route.Path] = route
		if route.Handler == nil || route.Summary == "" || route.Status == 0 {
			t.Errorf("%s %s is incomplete", route.Method, route.Path)
		}
	}
	public := map[string]bool{"/api/v1/auth/register": true, "/api/v1/auth/login": true,
		"/api/v1/auth/refresh": true, "/api/v1/auth/logout": true}
	for _, key := range required {
		route, ok := byKey[key]
		if !ok {
			t.Errorf("missing %s", key)
			continue
		}
		if !public[route.Path] && route.Access == httpx.Public {
			t.Errorf("%s is unprotected", key)
		}
	}
	for _, route := range Routes() {
		if strings.Contains(route.Path, "/admin/") && route.Access != httpx.Admin {
			t.Errorf("%s %s must require the admin role", route.Method, route.Path)
		}
	}
}

func TestDocumentCoversEveryRouteAndResolves(t *testing.T) {
	routes := Routes()
	raw, err := json.Marshal(OpenAPI(routes))
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Paths      map[string]map[string]any `json:"paths"`
		Components struct {
			Schemas map[string]any `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	for _, route := range routes {
		if document.Paths[route.Path][strings.ToLower(route.Method)] == nil {
			t.Errorf("undocumented: %s %s", route.Method, route.Path)
		}
	}
	operations := 0
	for _, item := range document.Paths {
		operations += len(item)
	}
	if operations != len(routes) {
		t.Errorf("document has %d operations for %d routes", operations, len(routes))
	}
	for _, match := range regexp.MustCompile(`#/components/schemas/([^"]+)`).FindAllStringSubmatch(string(raw), -1) {
		if document.Components.Schemas[match[1]] == nil {
			t.Errorf("dangling schema reference %s", match[1])
		}
	}
}

// The committed copy must match what the server serves. Regenerate with
// UPDATE_OPENAPI=1 go test ./apps/api/internal/server
func TestCommittedDocumentIsCurrent(t *testing.T) {
	const path = "../../../../docs/api/openapi.json"
	want, err := json.MarshalIndent(OpenAPI(Routes()), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	if os.Getenv("UPDATE_OPENAPI") == "1" {
		if err := os.WriteFile(path, want, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with UPDATE_OPENAPI=1)", err)
	}
	if strings.ReplaceAll(string(got), "\r\n", "\n") != string(want) {
		t.Fatal("docs/api/openapi.json is out of date (run with UPDATE_OPENAPI=1)")
	}
}
