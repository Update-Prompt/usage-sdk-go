package updateprompt

import (
	"bytes"
	"encoding/json"
	"time"
)

// Limits on one batch, from the Usage API
const (
	maxBatchReports = 1000
	// maxBatchBytes stays under the API's 1 MB with room to spare
	maxBatchBytes = 1<<20 - 4096
)

// batch is one request's worth of reports, ready to send
type batch struct {
	kind    reportKind
	body    []byte
	reports int
	calls   uint64
	// cost is its reports' cost, released from pendingBytes once the batch is
	// done or dropped
	cost int
	// idempotencyKey is set on the first try and kept for every retry
	idempotencyKey string
	// tries counts failed tries, for the backoff
	tries int
}

// report is one report as the Usage API takes it
type report struct {
	Method    string         `json:"method"`
	Host      string         `json:"host"`
	Route     string         `json:"route,omitempty"`
	Path      string         `json:"path,omitempty"`
	Consumer  string         `json:"consumer,omitempty"`
	Timestamp string         `json:"timestamp"`
	Count     uint64         `json:"count"`
	Applied   *reportApplied `json:"applied,omitempty"`
}

// makeBatches turns counts into batches of at most maxBatchReports reports and
// maxBatchBytes bytes, one kind of report per batch, each with its reports'
// cost. It empties counts as it goes, so a report isn't held twice, and keeps
// no buffer beyond the batches' bodies. It also returns the cost and the calls
// of the reports too large for any batch.
func makeBatches(counts map[reportKey]*tally) (batches []*batch, skippedCost int, skippedCalls uint64) {
	open := map[reportKind]*batch{}
	bodies := map[*batch]*bytes.Buffer{}
	finish := func(b *batch) {
		bodies[b].WriteString("]}")
		// A copy, so the buffer's spare capacity isn't kept while it waits
		b.body = bytes.Clone(bodies[b].Bytes())
		delete(bodies, b)
		delete(open, b.kind)
		batches = append(batches, b)
	}
	for key, t := range counts {
		delete(counts, key)
		encoded, err := json.Marshal(key.report(t))
		if err != nil || len(encoded)+len(`{"reports":[]}`) > maxBatchBytes {
			// Only possible with a path of nearly 1 MB, which the API would refuse
			skippedCost += key.cost()
			skippedCalls += t.calls
			continue
		}
		current := open[key.kind]
		if current != nil && (current.reports == maxBatchReports ||
			bodies[current].Len()+1+len(encoded)+len("]}") > maxBatchBytes) {
			finish(current)
			current = nil
		}
		if current == nil {
			current = &batch{kind: key.kind}
			bodies[current] = &bytes.Buffer{}
			bodies[current].WriteString(`{"reports":[`)
			open[key.kind] = current
		} else {
			bodies[current].WriteByte(',')
		}
		bodies[current].Write(encoded)
		current.reports++
		current.calls += t.calls
		current.cost += key.cost()
	}
	for _, kind := range []reportKind{routeReport, pathReport} {
		if current := open[kind]; current != nil {
			finish(current)
		}
	}
	return batches, skippedCost, skippedCalls
}

// report returns the report for the tally's calls with this key
func (key reportKey) report(t *tally) report {
	r := report{
		Method:    key.method,
		Host:      key.host,
		Consumer:  key.consumer,
		Timestamp: time.Unix(key.minute, 0).UTC().Format(time.RFC3339),
		Count:     t.calls,
		Applied:   parseAppliedKey(key.applied),
	}
	if key.kind == routeReport {
		r.Route = key.endpoint
	} else {
		r.Path = key.endpoint
	}
	return r
}
