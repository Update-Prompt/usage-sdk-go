package updateprompt

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Given a ServeMux with patterns, with and without method and host
// When they are called
// Then calls are reported under the pattern's path, with nothing from the query string
func TestMiddlewareReportsTheServeMuxPattern(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /orders/{id}", ok)
	mux.HandleFunc("api.example.com/items/{id}", ok)
	handler := client.Middleware(mux)

	serve(handler, "GET", "http://api.example.com/orders/8812?expand=items&page=2")
	serve(handler, "GET", "http://api.example.com/orders/8813")
	serve(handler, "POST", "http://api.example.com/items/5")
	flush(t, client)

	reports := gateway.reports("/v1/usage")
	expected := map[string]report{
		"/orders/{id}": {Method: "GET", Host: "api.example.com", Route: "/orders/{id}",
			Timestamp: "2026-10-26T12:30:00Z", Count: 2},
		"/items/{id}": {Method: "POST", Host: "api.example.com", Route: "/items/{id}",
			Timestamp: "2026-10-26T12:30:00Z", Count: 1},
	}
	expectReportSet(t, reports, expected)
	expectNothingFromTheQuery(t, gateway)
}

// Given a ServeMux without a pattern for the path, and a handler without any router
// When a missing path gets 404 and the plain handler answers 200
// Then the 404 isn't counted and the other is reported by raw path, without its query string
func TestMiddlewareSkips404sWithoutRoute(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /orders/{id}", ok)

	serve(client.Middleware(mux), "GET", "http://api.example.com/.env")
	serve(client.Middleware(http.HandlerFunc(ok)), "GET", "http://api.example.com/orders/8812?token=secret")
	flush(t, client)

	expectReports(t, gateway.reports("/v1/usage/paths"), []report{{Method: "GET", Host: "api.example.com",
		Path: "/orders/8812", Timestamp: "2026-10-26T12:30:00Z", Count: 1}})
	if got := gateway.reports("/v1/usage"); len(got) != 0 {
		t.Errorf("Expected no route reports, got %+v", got)
	}
}

// Given a ServeMux with a GET pattern and a route that answers 405 itself
// When the GET pattern's path is called with a made-up method and gets the
// mux's 405, and the other route answers its own 405
// Then the mux's 405 isn't counted and the route's is, under its pattern
func TestMiddlewareSkips405sWithoutRoute(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /orders/{id}", ok)
	mux.HandleFunc("/items/{id}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	})
	handler := client.Middleware(mux)

	serve(handler, "FOO1", "http://api.example.com/orders/1")
	serve(handler, "FOO2", "http://api.example.com/items/1")
	flush(t, client)

	expectReports(t, gateway.reports("/v1/usage"), []report{{Method: "FOO2", Host: "api.example.com",
		Route: "/items/{id}", Timestamp: "2026-10-26T12:30:00Z", Count: 1}})
	if got := gateway.reports("/v1/usage/paths"); len(got) != 0 {
		t.Errorf("Expected no path reports, got %+v", got)
	}
}

// Given a route that answers 404 itself, such as a missing order
// When it is called
// Then it is counted under its route
func TestMiddlewareCounts404sWithRoute(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /orders/{id}", http.NotFound)

	serve(client.Middleware(mux), "GET", "http://api.example.com/orders/1")
	flush(t, client)

	if got := gateway.reports("/v1/usage"); len(got) != 1 || got[0].Route != "/orders/{id}" {
		t.Errorf("Expected one report for /orders/{id}, got %+v", got)
	}
}

// Given Options.Route
// When a call is served
// Then its result is the route, ahead of the ServeMux pattern
func TestMiddlewareUsesTheRouteOption(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)
	client.route = func(*http.Request) string { return "/custom/{id}" }
	mux := http.NewServeMux()
	mux.HandleFunc("GET /orders/{id}", ok)

	serve(client.Middleware(mux), "GET", "http://api.example.com/orders/1")
	flush(t, client)

	if got := gateway.reports("/v1/usage"); len(got) != 1 || got[0].Route != "/custom/{id}" {
		t.Errorf("Expected one report for /custom/{id}, got %+v", got)
	}
}

// Given a handler that calls SetConsumer on a request derived from the one it got,
// and a client with Options.Consumer reading a header
// When calls with and without SetConsumer are served
// Then SetConsumer wins, and the option is used otherwise
func TestMiddlewareTakesTheConsumer(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)
	client.consumer = ConsumerFromHeader("X-Client-Id")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /set", func(w http.ResponseWriter, r *http.Request) {
		type key struct{}
		derived := r.WithContext(context.WithValue(r.Context(), key{}, "user"))
		SetConsumer(derived, "from-auth")
	})
	mux.HandleFunc("GET /header", ok)

	serve(client.Middleware(mux), "GET", "http://h/set", "X-Client-Id", "from-header")
	serve(client.Middleware(mux), "GET", "http://h/header", "X-Client-Id", "from-header")
	flush(t, client)

	consumers := map[string]string{}
	for _, r := range gateway.reports("/v1/usage") {
		consumers[r.Route] = r.Consumer
	}
	if consumers["/set"] != "from-auth" || consumers["/header"] != "from-header" {
		t.Errorf("Expected from-auth and from-header, got %v", consumers)
	}
}

// Given a handler that panics before writing
// When it is called
// Then the panic still reaches the caller and the call is counted
func TestMiddlewareCountsPanics(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /boom", func(http.ResponseWriter, *http.Request) { panic("boom") })

	func() {
		defer func() {
			if recover() != "boom" {
				t.Errorf("Expected the panic to reach the caller")
			}
		}()
		serve(client.Middleware(mux), "GET", "http://h/boom")
	}()
	flush(t, client)

	if got := gateway.reports("/v1/usage"); len(got) != 1 || got[0].Route != "/boom" {
		t.Errorf("Expected one report for /boom, got %+v", got)
	}
}

// Given a writer that can flush but not hijack
// When a handler checks the writer it gets through the middleware, and copies a body into it
// Then it can flush, can't hijack, and the body arrives
func TestMiddlewareKeepsTheWriterInterfaces(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)
	handler := client.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := w.(http.Hijacker); ok {
			t.Error("Expected no http.Hijacker")
		}
		_, _ = io.Copy(w, strings.NewReader("body"))
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Fatal("Expected an http.Flusher")
		}
		flusher.Flush()
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest("GET", "http://h/stream", nil))

	if !recorder.Flushed || recorder.Body.String() != "body" {
		t.Errorf("Expected the body flushed, got flushed %v, body %q", recorder.Flushed, recorder.Body.String())
	}
}

// Given writers that can flush, hijack, both, or neither
// When a handler checks the writer it gets through the middleware, and hijacks when it can
// Then it can do exactly what the writer below can, and the hijack reaches that writer
func TestMiddlewareKeepsHijackers(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)
	cases := []struct {
		name              string
		writer            http.ResponseWriter
		flusher, hijacker bool
	}{
		{"flush only", httptest.NewRecorder(), true, false},
		{"hijack only", hijackWriter{plainWriter{httptest.NewRecorder()}}, false, true},
		{"flush and hijack", flushHijackWriter{httptest.NewRecorder()}, true, true},
		{"neither", plainWriter{httptest.NewRecorder()}, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			handler := client.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, ok := w.(http.Flusher); ok != c.flusher {
					t.Errorf("Expected http.Flusher %v, got %v", c.flusher, ok)
				}
				hijacker, ok := w.(http.Hijacker)
				if ok != c.hijacker {
					t.Errorf("Expected http.Hijacker %v, got %v", c.hijacker, ok)
				}
				if ok {
					if _, _, err := hijacker.Hijack(); !errors.Is(err, errHijacked) {
						t.Errorf("Expected the hijack to reach the writer below, got %v", err)
					}
				}
			}))
			handler.ServeHTTP(c.writer, httptest.NewRequest("GET", "http://h/socket", nil))
		})
	}
}

// Given a handler without any router that sends 103 Early Hints, then 404
// When it is called
// Then the 404 is the call's status, so it isn't counted
func TestMiddlewareTakesTheStatusAfterAn1xx(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)
	handler := client.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusEarlyHints)
		w.WriteHeader(http.StatusNotFound)
	}))

	serve(handler, "GET", "http://api.example.com/.env")
	flush(t, client)

	expectStats(t, client, Stats{})
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func ok(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

// serve calls handler, with header name and value pairs
func serve(handler http.Handler, method, url string, headers ...string) {
	request := httptest.NewRequest(method, url, nil)
	for i := 0; i+1 < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	handler.ServeHTTP(httptest.NewRecorder(), request)
}

// expectReportSet compares reports by route, in any order
func expectReportSet(t *testing.T, got []report, expected map[string]report) {
	t.Helper()
	if len(got) != len(expected) {
		t.Fatalf("Expected %d reports, got %+v", len(expected), got)
	}
	for _, r := range got {
		expectReports(t, []report{r}, []report{expected[r.Route]})
	}
}

// plainWriter is a writer that can neither flush nor hijack
type plainWriter struct{ http.ResponseWriter }

// hijackWriter is a writer that can hijack but not flush
type hijackWriter struct{ plainWriter }

func (hijackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) { return nil, nil, errHijacked }

// flushHijackWriter is a writer that can flush and hijack
type flushHijackWriter struct{ *httptest.ResponseRecorder }

func (flushHijackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) { return nil, nil, errHijacked }

// errHijacked shows that a hijack reached the test's writer
var errHijacked = errors.New("hijacked")
