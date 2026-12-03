package updateprompt

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Call is one call to an endpoint of your API, for [Client.Record]
type Call struct {
	// Method is the HTTP method, such as GET
	Method string
	// Host is the host that was called, such as api.example.com
	Host string
	// Route is the route template, such as /orders/{id}. Set Route or Path.
	Route string
	// Path is the raw path, such as /orders/8812, used when there is no
	// Route. Update Prompt turns it into a route. A query string is cut off:
	// nothing from it is sent.
	Path string
	// Consumer is the id of the consumer that called. Empty means no consumer
	// id.
	Consumer string
	// Time is when the call was made. Zero means now.
	Time time.Time
	// Applied is what the call's response got from the deprecation signals.
	// Nil means unknown, such as before the signals were read.
	Applied *Applied
}

// Applied is what a call's response got from the deprecation signals, for
// [Call]. Update Prompt shows how many calls got what they should.
type Applied struct {
	// Headers are the names of the headers added from the signals. Never list
	// other headers of the response; values aren't reported either.
	Headers []string
	// Status is the status of the refusal sent instead of your handler's
	// response, or 0 when your handler answered
	Status int
}

// reportKind is the Usage API endpoint a report is sent to
type reportKind int

const (
	routeReport reportKind = iota
	pathReport
)

// reportKey is what calls are counted by: calls with the same key in the same
// minute become one report
type reportKey struct {
	kind     reportKind
	method   string
	host     string
	endpoint string // the route, or the raw path
	consumer string
	minute   int64 // Unix seconds, rounded down to the minute
	// applied is the call's Applied as appliedKey gives it, so calls that got
	// different responses are reported apart
	applied string
}

// appliedKey turns applied into a comparable key: empty for unknown, else the
// status and the header names, canonical, sorted and without duplicates.
// Names that aren't HTTP tokens and statuses that aren't HTTP statuses are
// left out.
func appliedKey(applied *Applied) string {
	if applied == nil {
		return ""
	}
	names := make([]string, 0, len(applied.Headers))
	for _, name := range applied.Headers {
		if validHeaderName(name) {
			names = append(names, http.CanonicalHeaderKey(name))
		}
	}
	slices.Sort(names)
	status := applied.Status
	if status < 100 || status > 599 {
		status = 0
	}
	return strconv.Itoa(status) + ":" + strings.Join(slices.Compact(names), ",")
}

// reportApplied is a report's applied as the Usage API takes it
type reportApplied struct {
	Headers []string `json:"headers"`
	Status  int      `json:"status,omitempty"`
}

// parseAppliedKey turns an appliedKey back into what the report sends, or nil
// for unknown
func parseAppliedKey(key string) *reportApplied {
	status, names, found := strings.Cut(key, ":")
	if !found {
		return nil
	}
	applied := &reportApplied{Headers: []string{}}
	applied.Status, _ = strconv.Atoi(status)
	if names != "" {
		applied.Headers = strings.Split(names, ",")
	}
	return applied
}

// tally is what a report adds up: its calls
type tally struct {
	calls uint64
}

// Limits that keep memory bounded whatever the requests hold
const (
	// maxKeyBytes caps the method, host, route or path, consumer and applied
	// header names of a call together. The API refuses far shorter values, so
	// only junk is dropped.
	maxKeyBytes = 8 << 10
	// maxPendingBytes caps the reports kept in memory, counting and waiting to
	// be sent together, each costing what reportKey.cost says
	maxPendingBytes = 16 << 20
	// reportOverhead is what a report costs on top of its key's bytes
	reportOverhead = 64
)

// cost is what the report with this key counts against maxPendingBytes
func (key reportKey) cost() int {
	return len(key.method) + len(key.host) + len(key.endpoint) + len(key.consumer) + len(key.applied) + reportOverhead
}

// Record counts one call. It never blocks on the network. A call without a
// Route or Path is ignored, and a query string in either is cut off.
func (client *Client) Record(call Call) {
	call.Route, _, _ = strings.Cut(call.Route, "?")
	call.Path, _, _ = strings.Cut(call.Path, "?")
	if client.apiKey == "" || (call.Route == "" && call.Path == "") {
		return
	}
	at := call.Time
	if at.IsZero() {
		at = client.now()
	}
	key := reportKey{
		kind:     routeReport,
		method:   call.Method,
		host:     call.Host,
		endpoint: call.Route,
		consumer: call.Consumer,
		minute:   at.Unix() - at.Unix()%60,
		applied:  appliedKey(call.Applied),
	}
	if call.Route == "" {
		key.kind = pathReport
		key.endpoint = call.Path
	}
	if len(key.method)+len(key.host)+len(key.endpoint)+len(key.consumer)+len(key.applied) > maxKeyBytes {
		client.dropped.Add(1)
		client.logOnce("a call's host, route, path, consumer or applied headers are too long to report, so it is dropped",
			"limit_bytes", maxKeyBytes)
		return
	}

	client.mu.Lock()
	defer client.mu.Unlock()
	if client.closed {
		client.dropped.Add(1)
		return
	}
	current, ok := client.counts[key]
	if !ok {
		cost := key.cost()
		if client.pendingBytes+cost > maxPendingBytes {
			client.dropped.Add(1)
			client.logOnce("too many distinct calls waiting to be sent, so new ones are dropped",
				"limit_bytes", maxPendingBytes)
			return
		}
		client.pendingBytes += cost
		current = &tally{}
		client.counts[key] = current
	}
	current.calls++
	client.counted.Add(1)
}

// queueCounts turns the counts so far into batches at the end of the queue
func (client *Client) queueCounts() {
	// The reports keep their bytes in pendingBytes while they are encoded, and
	// the batches take them over
	client.mu.Lock()
	counts := client.counts
	client.counts = map[reportKey]*tally{}
	client.mu.Unlock()
	if len(counts) == 0 {
		return
	}
	batches, skippedCost, skippedCalls := makeBatches(counts)
	if skippedCalls > 0 {
		client.dropped.Add(skippedCalls)
		client.logOnce("a report is too large to send, so its calls are dropped")
	}
	client.mu.Lock()
	client.queue = append(client.queue, batches...)
	client.pendingBytes -= skippedCost
	client.mu.Unlock()
}
