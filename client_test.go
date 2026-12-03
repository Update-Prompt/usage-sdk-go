package updateprompt

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Given base URLs that are https, or http to this machine, and others that
// aren't
// When a client is made with each
// Then only the others leave it disabled, with its API key cleared
func TestNewClientRefusesInsecureBaseURLs(t *testing.T) {
	for baseURL, allowed := range map[string]bool{
		"https://usage.updateprompt.com": true,
		"https://usage.example.com:8443": true,
		"http://localhost:8085":          true,
		"http://LOCALHOST":               true,
		"http://127.0.0.1:8085":          true,
		"http://[::1]:8085":              true,
		"http://usage.updateprompt.com":  false,
		"http://127.0.0.2":               false,
		"http://localhost.example.com":   false,
		"ftp://usage.updateprompt.com":   false,
		"usage.updateprompt.com":         false,
		"https://":                       false,
	} {
		client := newClient(Options{APIKey: testAPIKey, BaseURL: baseURL})
		if enabled := client.disabled == "" && client.apiKey != ""; enabled != allowed {
			t.Errorf("Expected %s to be allowed: %v, got %v", baseURL, allowed, enabled)
		}
	}
}

// Given a client with an http base URL to another machine
// When a call is recorded
// Then nothing is counted and the client logs why
func TestNewWithInsecureBaseURLDoesNothing(t *testing.T) {
	var logs bytes.Buffer
	client := New(Options{APIKey: testAPIKey, BaseURL: "http://usage.example.com",
		Logger: slog.New(slog.NewTextHandler(&logs, nil))})

	client.Record(Call{Method: "GET", Host: "h", Route: "/r"})
	if err := client.Close(t.Context()); err != nil {
		t.Fatalf("Expected Close to succeed, got %v", err)
	}

	expectStats(t, client, Stats{})
	if !strings.Contains(logs.String(), "must be https") {
		t.Errorf("Expected a log about https, got %q", logs.String())
	}
}

// Given a Usage API that redirects to another server
// When a batch is sent
// Then the redirect isn't followed, so the key never reaches the other server,
// and the batch's calls are dropped
func TestSendDoesNotFollowRedirects(t *testing.T) {
	other := newFakeGateway(t)
	redirecting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirecting.Close)
	client := newTestClient(&fakeGateway{Server: redirecting})

	client.Record(Call{Method: "GET", Host: "h", Route: "/r", Time: testTime})
	flush(t, client)

	if got := other.requestCount(); got != 0 {
		t.Errorf("Expected no requests to the other server, got %d", got)
	}
	expectStats(t, client, Stats{Counted: 1, Dropped: 1})
}
