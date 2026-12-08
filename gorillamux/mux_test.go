package updatepromptmux_test

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	updateprompt "github.com/Update-Prompt/usage-sdk-go"
	updatepromptmux "github.com/Update-Prompt/usage-sdk-go/gorillamux"
	"github.com/Update-Prompt/usage-sdk-go/internal/usagetest"
	"github.com/gorilla/mux"
)

// Given a gorilla/mux router with the middleware, a route and a subrouter
// When both routes are called, one with query parameters
// Then each call is reported under its full path template, with nothing from the query string
func TestMiddlewareReportsThePathTemplate(t *testing.T) {
	client, api := usagetest.NewClient(t)
	router := mux.NewRouter()
	router.Use(updatepromptmux.Middleware(client))
	router.HandleFunc("/orders/{id}", ok).Methods("GET")
	router.PathPrefix("/admin").Subrouter().HandleFunc("/users/{id}", ok).Methods("DELETE")

	serve(router, "GET", "http://api.example.com/orders/8812?expand=items")
	serve(router, "DELETE", "http://api.example.com/admin/users/7")

	expectReports(t, api.Reports(t, client), []usagetest.Report{
		{Method: "DELETE", Host: "api.example.com", Route: "/admin/users/{id}", Count: 1},
		{Method: "GET", Host: "api.example.com", Route: "/orders/{id}", Count: 1},
	})
}

// Given a gorilla/mux router with the middleware
// When a path with no route is called and gets 404
// Then it isn't counted
func TestMiddlewareSkipsUnmatchedRoutes(t *testing.T) {
	client, api := usagetest.NewClient(t)
	router := mux.NewRouter()
	router.Use(updatepromptmux.Middleware(client))
	router.HandleFunc("/orders/{id}", ok)

	serve(router, "GET", "http://api.example.com/.env")

	expectReports(t, api.Reports(t, client), nil)
}

// Given a gorilla/mux router with the middleware and an authentication middleware that sets the consumer
// When a route is called
// Then the call is reported with that consumer
func TestMiddlewareTakesTheConsumer(t *testing.T) {
	client, api := usagetest.NewClient(t)
	router := mux.NewRouter()
	router.Use(updatepromptmux.Middleware(client), authenticate)
	router.HandleFunc("/orders/{id}", ok)

	serve(router, "GET", "http://api.example.com/orders/1")

	expectReports(t, api.Reports(t, client), []usagetest.Report{
		{Method: "GET", Host: "api.example.com", Route: "/orders/{id}", Consumer: "acme-mobile", Count: 1},
	})
}

// Given a gorilla/mux router with the middleware and an API past its sunset
// When a route and a path with no route are called
// Then the route is refused with 410 before its handler and counted, and the
// other gets gorilla/mux's 404 without signals
func TestMiddlewareAppliesSignals(t *testing.T) {
	client, api := usagetest.NewClientWithSignals(t, usagetest.Sunset)
	called := false
	router := mux.NewRouter()
	router.Use(updatepromptmux.Middleware(client))
	router.HandleFunc("/orders/{id}", func(http.ResponseWriter, *http.Request) { called = true })

	route := record(router, "GET", "http://api.example.com/orders/1")
	missing := record(router, "GET", "http://api.example.com/.env")
	if route.Code != http.StatusGone || route.Header().Get("Deprecation") != "@1767225600" || called {
		t.Errorf("Expected 410 with Deprecation, without the handler, got %d %v, handler called %v", route.Code, route.Header(), called)
	}
	if missing.Code != http.StatusNotFound || missing.Header().Get("Deprecation") != "" {
		t.Errorf("Expected the router's 404 without Deprecation, got %d %v", missing.Code, missing.Header())
	}
	expectReports(t, api.Reports(t, client), []usagetest.Report{
		{Method: "GET", Host: "api.example.com", Route: "/orders/{id}", Count: 1},
	})
}

// Given a gorilla/mux router with the middleware and the endpoint GET /orders/{id} past its
// sunset
// When it and another route are called
// Then the endpoint is refused with 410 before its handler, the other route
// answers as usual, and both are counted
func TestMiddlewareAppliesEndpointSignals(t *testing.T) {
	client, api := usagetest.NewClientWithSignals(t, usagetest.EndpointSunset("/orders/{id}"))
	called := false
	router := mux.NewRouter()
	router.Use(updatepromptmux.Middleware(client))
	router.HandleFunc("/orders/{id}", func(http.ResponseWriter, *http.Request) { called = true })
	router.HandleFunc("/users/{id}", ok)

	endpoint := record(router, "GET", "http://api.example.com/orders/1")
	other := record(router, "GET", "http://api.example.com/users/1")
	if endpoint.Code != http.StatusGone || endpoint.Header().Get("Deprecation") != "@1767225600" || called {
		t.Errorf("Expected 410 with Deprecation, without the handler, got %d %v, handler called %v", endpoint.Code, endpoint.Header(), called)
	}
	if other.Code != http.StatusOK || other.Header().Get("Deprecation") != "" {
		t.Errorf("Expected 200 without Deprecation, got %d %v", other.Code, other.Header())
	}
	if reports := api.Reports(t, client); len(reports) != 2 {
		t.Errorf("Expected both calls counted, got %+v", reports)
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func ok(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

func authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		updateprompt.SetConsumer(r, "acme-mobile")
		next.ServeHTTP(w, r)
	})
}

func serve(handler http.Handler, method, url string) {
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(method, url, nil))
}

func expectReports(t *testing.T, got, expected []usagetest.Report) {
	t.Helper()
	if !reflect.DeepEqual(got, expected) {
		t.Errorf("Expected reports %+v, got %+v", expected, got)
	}
}

// record calls handler and returns its response
func record(handler http.Handler, method, url string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(method, url, nil))
	return recorder
}
