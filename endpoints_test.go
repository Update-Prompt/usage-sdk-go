package updateprompt

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// Given an API deprecated with headers and one endpoint of it past its sunset
// When calls are matched by method, host and route in their different forms
// Then the calls to that endpoint are refused with its entry, and every other
// call gets the API's headers
func TestEndpointSignalsMatchMethodHostAndRoute(t *testing.T) {
	tests := []struct {
		name, method, url, template string
		refused                     bool
	}{
		{name: "template", method: "GET", url: "http://api.example.com/orders/1", template: "/orders/{id}", refused: true},
		{name: "method and host in another case", method: "get", url: "http://API.Example.com/orders/1", template: "/orders/{id}", refused: true},
		{name: "template with a trailing slash", method: "GET", url: "http://api.example.com/orders/1/", template: "/orders/{id}/", refused: true},
		{name: "path with a number", method: "GET", url: "http://api.example.com/orders/8812", refused: true},
		{name: "path with a UUID in upper case", method: "GET", url: "http://api.example.com/orders/3F2A9C1E-7B4D-4A80-9C1E-7B4D6A803F2A", refused: true},
		{name: "path with 16 hex digits and a trailing slash", method: "GET", url: "http://api.example.com/orders/3f2a9c1e7b4d6a80/", refused: true},
		{name: "path with a query string", method: "GET", url: "http://api.example.com/orders/8812?expand=items", refused: true},
		{name: "path with a word in place of the id", method: "GET", url: "http://api.example.com/orders/export"},
		{name: "path with 15 hex digits", method: "GET", url: "http://api.example.com/orders/3f2a9c1e7b4d6a8"},
		{name: "other method", method: "POST", url: "http://api.example.com/orders/1", template: "/orders/{id}"},
		{name: "other host", method: "GET", url: "http://api.example.com:8080/orders/1", template: "/orders/{id}"},
		{name: "route in another case", method: "GET", url: "http://api.example.com/Orders/1", template: "/Orders/{id}"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := newClient(Options{APIKey: testAPIKey})
			client.now = func() time.Time { return testTime }
			client.signals.Store(validDocument(endpointDocument("GET", "api.example.com", "/orders/{id}")))

			recorder := httptest.NewRecorder()
			refused := client.SignalsForRoute(newRequest(test.method, test.url), test.template).Apply(recorder)

			if refused != test.refused {
				t.Errorf("Expected refused %v, got %v with %d", test.refused, refused, recorder.Code)
			}
			if !test.refused && recorder.Header().Get("Deprecation") != "@1767225600" {
				t.Errorf("Expected the API's Deprecation, got %v", recorder.Header())
			}
		})
	}
}

// Given an endpoint listed with an entry that hasn't started, in an API
// deprecated with headers
// When it is called
// Then nothing is added: its own entries replace the API's
func TestEndpointSignalsReplaceTheAPIsBeforeTheyStart(t *testing.T) {
	client := newClient(Options{APIKey: testAPIKey})
	client.now = func() time.Time { return testTime }
	document := endpointDocument("GET", "api.example.com", "/orders/{id}")
	document.Endpoints[0].Responses[0].From = testTime.Add(time.Hour)
	client.signals.Store(validDocument(document))

	recorder := httptest.NewRecorder()
	refused := client.SignalsForRoute(newRequest("GET", "http://api.example.com/orders/1"), "/orders/{id}").Apply(recorder)

	if refused || len(recorder.Header()) != 0 {
		t.Errorf("Expected nothing applied, got refused %v, headers %v", refused, recorder.Header())
	}
}

// Given Options.Route and an endpoint past its sunset under that route
// When a call is matched with another template
// Then the route from Options.Route finds the endpoint, as the call is reported
func TestEndpointSignalsUseTheReportedRoute(t *testing.T) {
	client := newClient(Options{APIKey: testAPIKey, Route: func(*http.Request) string { return "/v1/orders/{id}" }})
	client.now = func() time.Time { return testTime }
	client.signals.Store(validDocument(endpointDocument("GET", "api.example.com", "/v1/orders/{id}")))

	recorder := httptest.NewRecorder()
	refused := client.SignalsForRoute(newRequest("GET", "http://api.example.com/orders/1"), "/orders/{id}").Apply(recorder)

	if !refused {
		t.Errorf("Expected the call refused, got %d", recorder.Code)
	}
}

// Given an endpoint listed twice, first refused and then with headers only,
// and endpoints listed without a method or a route
// When the document is read
// Then the first listing is kept, and those without a method or a route are
// left out
func TestEndpointSignalsKeepTheFirstListing(t *testing.T) {
	api := newFakeSignalsAPI(t, `{"responses": [], "endpoints": [
		{"method": "GET", "host": "api.example.com", "route": "/orders/{id}", "responses": [{"from": "2026-01-01T00:00:00Z", "appliesTo": "ALL", "status": 410, "code": "ENDPOINT_SUNSET"}]},
		{"method": "get", "host": "API.example.com", "route": "/orders/{id}/", "responses": [{"from": "2026-01-01T00:00:00Z", "appliesTo": "ALL", "headers": {"Deprecation": "@1767225600"}}]},
		{"method": "", "host": "api.example.com", "route": "/users", "responses": [{"from": "2026-01-01T00:00:00Z", "appliesTo": "ALL", "status": 410, "code": "ENDPOINT_SUNSET"}]},
		{"method": "GET", "host": "api.example.com", "route": "", "responses": [{"from": "2026-01-01T00:00:00Z", "appliesTo": "ALL", "status": 410, "code": "ENDPOINT_SUNSET"}]}
	], "unknown": true}`)
	client := newClient(Options{APIKey: testAPIKey, BaseURL: api.URL})
	client.now = func() time.Time { return testTime }
	client.readSignals(t.Context(), "")

	order := httptest.NewRecorder()
	orderRefused := client.SignalsForRoute(newRequest("GET", "http://api.example.com/orders/1"), "/orders/{id}").Apply(order)
	users := httptest.NewRecorder()
	usersRefused := client.SignalsForRoute(newRequest("GET", "http://api.example.com/users"), "/users").Apply(users)
	root := httptest.NewRecorder()
	rootRefused := client.SignalsForRoute(newRequest("GET", "http://api.example.com/"), "/").Apply(root)

	if !orderRefused || usersRefused || rootRefused {
		t.Errorf("Expected only the order refused, got %v (%d), %v (%d) and %v (%d)",
			orderRefused, order.Code, usersRefused, users.Code, rootRefused, root.Code)
	}
}

// Given a refusal with ENDPOINT_SUNSET
// When it is applied
// Then the body is the documented problem
func TestEndpointSignalsRefuseWithProblemDetails(t *testing.T) {
	client := newClient(Options{APIKey: testAPIKey})
	client.now = func() time.Time { return testTime }
	client.signals.Store(validDocument(endpointDocument("GET", "api.example.com", "/orders/{id}")))

	recorder := httptest.NewRecorder()
	client.SignalsForRoute(newRequest("GET", "http://api.example.com/orders/1"), "/orders/{id}").Apply(recorder)

	expected := `{"type":"https://docs.updateprompt.com/errors/endpoint-sunset","title":"Endpoint sunset","status":410,` +
		`"code":"ENDPOINT_SUNSET","detail":"This endpoint is no longer available. The Link header points to its migration guide."}`
	if recorder.Body.String() != expected {
		t.Errorf("Expected body %s, got %s", expected, recorder.Body.String())
	}
}

// Given a ServeMux behind the middleware and an endpoint past its sunset
// When the endpoint, another route and a path with no pattern are called
// Then the endpoint is refused and counted with the 410 applied, the other
// route gets the API's headers, and the mux's 404 gets nothing
func TestMiddlewareAppliesEndpointSignals(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)
	client.signals.Store(validDocument(endpointDocument("GET", "api.example.com", "/orders/{id}")))
	called := false
	mux := http.NewServeMux()
	mux.HandleFunc("GET /orders/{id}", func(http.ResponseWriter, *http.Request) { called = true })
	mux.HandleFunc("GET /users/{id}", ok)
	handler := client.Middleware(mux)

	endpoint := record(handler, "GET", "http://api.example.com/orders/1")
	other := record(handler, "GET", "http://api.example.com/users/1")
	missing := record(handler, "GET", "http://api.example.com/.env")
	flush(t, client)

	if endpoint.Code != http.StatusGone || called {
		t.Errorf("Expected 410 without the handler, got %d, handler called %v", endpoint.Code, called)
	}
	if other.Code != http.StatusOK || other.Header().Get("Deprecation") != "@1767225600" {
		t.Errorf("Expected 200 with the API's Deprecation, got %d %v", other.Code, other.Header())
	}
	if missing.Code != http.StatusNotFound || missing.Header().Get("Deprecation") != "" {
		t.Errorf("Expected the mux's 404 without Deprecation, got %d %v", missing.Code, missing.Header())
	}
	// One endpoint per batch, so the batches come in any order
	reports := gateway.reports("/v1/usage")
	slices.SortFunc(reports, func(a, b report) int { return strings.Compare(a.Route, b.Route) })
	expectReports(t, reports, []report{
		{Method: "GET", Host: "api.example.com", Route: "/orders/{id}", Timestamp: "2026-10-26T12:30:00Z", Count: 1,
			Applied: &reportApplied{Headers: []string{}, Status: 410}},
		{Method: "GET", Host: "api.example.com", Route: "/users/{id}", Timestamp: "2026-10-26T12:30:00Z", Count: 1,
			Applied: &reportApplied{Headers: []string{"Deprecation"}}},
	})
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// endpointDocument returns a document of an API deprecated with headers, with
// the endpoint method host route refused with 410 ENDPOINT_SUNSET
func endpointDocument(method, host, route string) rawSignalsDocument {
	var document rawSignalsDocument
	raw := `{"responses": [{"from": "2026-01-01T00:00:00Z", "appliesTo": "ALL", "headers": {"Deprecation": "@1767225600"}}],
		"endpoints": [{"method": "` + method + `", "host": "` + host + `", "route": "` + route + `",
		"responses": [{"from": "2026-01-01T00:00:00Z", "appliesTo": "ALL", "status": 410, "code": "ENDPOINT_SUNSET"}]}]}`
	if err := json.Unmarshal([]byte(raw), &document); err != nil {
		panic(err)
	}
	return document
}
