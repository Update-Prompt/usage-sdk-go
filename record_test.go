package updateprompt

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

var testTime = time.Date(2026, 10, 26, 12, 30, 15, 0, time.UTC)

// Given calls with the same method, host, route, consumer and minute
// When they are flushed
// Then they arrive as one report with their count, at the minute's start
func TestRecordAddsUpTheSameCall(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)

	for range 3 {
		client.Record(Call{Method: "GET", Host: "api.example.com", Route: "/orders/{id}",
			Consumer: "acme", Time: testTime})
	}
	flush(t, client)

	reports := gateway.reports("/v1/usage")
	expectReports(t, reports, []report{{Method: "GET", Host: "api.example.com", Route: "/orders/{id}",
		Consumer: "acme", Timestamp: "2026-10-26T12:30:00Z", Count: 3}})
	expectStats(t, client, Stats{Counted: 3, Sent: 3})
}

// Given calls whose Applied lists the same headers in another order, twice, in
// lower case or with invalid names and statuses,
// one with a status, and one without Applied
// When they are flushed
// Then the same headers add up, sorted and once, and the others are reports of
// their own, the one without Applied leaving the field out
func TestRecordCountsPerApplied(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)

	base := Call{Method: "GET", Host: "api.example.com", Route: "/orders", Time: testTime}
	for _, applied := range []*Applied{
		{Headers: []string{"Sunset", "Deprecation"}},
		{Headers: []string{"Deprecation", "Sunset", "Sunset"}},
		{Headers: []string{"sunset", "deprecation", "", "Bad,Name"}, Status: 1000},
		{Headers: []string{"Deprecation"}, Status: 410},
		nil,
	} {
		call := base
		call.Applied = applied
		client.Record(call)
	}
	flush(t, client)

	got := map[string]report{}
	for _, report := range gateway.reports("/v1/usage") {
		key := "unknown"
		if report.Applied != nil {
			key = strings.Join(report.Applied.Headers, ",") + " " + http.StatusText(report.Applied.Status)
		}
		got[key] = report
	}
	if len(got) != 3 || got["Deprecation,Sunset "].Count != 3 || got["Deprecation Gone"].Count != 1 ||
		got["unknown"].Count != 1 {
		t.Errorf("Expected 3 calls with Deprecation and Sunset, 1 with a 410 and 1 unknown, got %+v", got)
	}
}

// Given calls that differ in one field each
// When they are flushed
// Then each becomes its own report
func TestRecordKeepsDifferentCallsApart(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)

	base := Call{Method: "GET", Host: "api.example.com", Route: "/orders", Time: testTime}
	calls := []Call{base}
	for _, change := range []func(*Call){
		func(c *Call) { c.Method = "POST" },
		func(c *Call) { c.Host = "eu.api.example.com" },
		func(c *Call) { c.Route = "/orders/{id}" },
		func(c *Call) { c.Consumer = "acme" },
		func(c *Call) { c.Time = testTime.Add(time.Minute) },
	} {
		call := base
		change(&call)
		calls = append(calls, call)
	}
	for _, call := range calls {
		client.Record(call)
	}
	flush(t, client)

	if got := len(gateway.reports("/v1/usage")); got != len(calls) {
		t.Fatalf("Expected %d reports, got %d", len(calls), got)
	}
}

// Given calls with a raw path, one with a query string, and a route with one
// When they are flushed
// Then the paths are sent to /v1/usage/paths as one report, and the route to
// /v1/usage, with nothing from the query string
func TestRecordSendsPathsToThePathsEndpoint(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)

	client.Record(Call{Method: "GET", Host: "api.example.com", Path: "/orders/8812?expand=items&token=secret",
		Time: testTime})
	client.Record(Call{Method: "GET", Host: "api.example.com", Path: "/orders/8812", Time: testTime})
	client.Record(Call{Method: "GET", Host: "api.example.com", Route: "/orders/{id}?page=2", Time: testTime})
	flush(t, client)

	expectReports(t, gateway.reports("/v1/usage/paths"), []report{{Method: "GET", Host: "api.example.com",
		Path: "/orders/8812", Timestamp: "2026-10-26T12:30:00Z", Count: 2}})
	expectReports(t, gateway.reports("/v1/usage"), []report{{Method: "GET", Host: "api.example.com",
		Route: "/orders/{id}", Timestamp: "2026-10-26T12:30:00Z", Count: 1}})
	expectNothingFromTheQuery(t, gateway)
}

// Given a call whose path is longer than 8 KB
// When it is recorded
// Then it is dropped, not kept in memory
func TestRecordDropsHugeCalls(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)

	client.Record(Call{Method: "GET", Host: "h", Path: "/" + strings.Repeat("x", maxKeyBytes), Time: testTime})
	flush(t, client)

	expectStats(t, client, Stats{Dropped: 1})
	if got := gateway.requestCount(); got != 0 {
		t.Errorf("Expected no requests, got %d", got)
	}
}

// Given a call with neither route nor path, and a call without a time
// When they are recorded
// Then the first is ignored and the second counts at the current minute
func TestRecordIgnoresCallsWithoutEndpoint(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)

	client.Record(Call{Method: "GET", Host: "h"})
	client.Record(Call{Method: "GET", Host: "h", Route: "/r"})
	flush(t, client)

	expectReports(t, gateway.reports("/v1/usage"), []report{{Method: "GET", Host: "h", Route: "/r",
		Timestamp: "2026-10-26T12:30:00Z", Count: 1}})
	expectStats(t, client, Stats{Counted: 1, Sent: 1})
}

// Given more than 1,000 distinct calls, then fewer than 1,000 calls with very long routes
// When each set is flushed
// Then every batch holds at most 1,000 reports and is under 1 MB
func TestRecordSplitsBatches(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)

	for i := range 2500 {
		client.Record(Call{Method: "GET", Host: "h", Route: "/r", Consumer: consumerID(i), Time: testTime})
	}
	flush(t, client)
	short := gateway.batches("/v1/usage")
	// Fewer than 1,000 reports, but about 1.8 MB: only the size limit splits them
	long := "/" + strings.Repeat("x", 2000)
	for i := range 900 {
		client.Record(Call{Method: "GET", Host: "h", Route: long, Consumer: consumerID(i), Time: testTime})
	}
	flush(t, client)
	all := gateway.batches("/v1/usage")

	expectBatches(t, short, 3, 2500)
	expectBatches(t, all[len(short):], 2, 900)
}

// Given a closed client
// When a call is recorded
// Then it is dropped
func TestRecordAfterCloseIsDropped(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)
	if err := client.Close(context.Background()); err != nil {
		t.Fatalf("Expected Close to succeed, got %v", err)
	}

	client.Record(Call{Method: "GET", Host: "h", Route: "/r"})

	expectStats(t, client, Stats{Dropped: 1})
}

// Given a client without an API key
// When a call is recorded and flushed
// Then nothing is counted or sent
func TestRecordWithoutAPIKeyDoesNothing(t *testing.T) {
	t.Setenv("UPDATE_PROMPT_API_KEY", "")
	gateway := newFakeGateway(t)
	client := New(Options{BaseURL: gateway.URL})

	client.Record(Call{Method: "GET", Host: "h", Route: "/r"})
	flush(t, client)
	if err := client.Close(context.Background()); err != nil {
		t.Fatalf("Expected Close to succeed, got %v", err)
	}

	expectStats(t, client, Stats{})
	if got := gateway.requestCount(); got != 0 {
		t.Errorf("Expected no requests, got %d", got)
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// expectNothingFromTheQuery checks that no batch the gateway got holds a query
// name or value
func expectNothingFromTheQuery(t *testing.T, gateway *fakeGateway) {
	t.Helper()
	for _, b := range gateway.allBatches() {
		for _, banned := range []string{"?", "queryParams", "expand", "page", "token", "secret"} {
			if strings.Contains(b.raw, banned) {
				t.Errorf("Expected nothing from the query string, got %q in %s", banned, b.raw)
			}
		}
	}
}

// expectBatches checks that the batches hold the reports in that many batches, each
// with at most 1,000 reports and under 1 MB
func expectBatches(t *testing.T, batches []receivedBatch, count, reports int) {
	t.Helper()
	total := 0
	for _, b := range batches {
		if b.reports > maxBatchReports || b.bytes >= 1<<20 {
			t.Errorf("Expected at most %d reports under 1 MB, got %d reports, %d bytes",
				maxBatchReports, b.reports, b.bytes)
		}
		total += b.reports
	}
	if total != reports || len(batches) != count {
		t.Errorf("Expected %d reports in %d batches, got %d in %d", reports, count, total, len(batches))
	}
}
