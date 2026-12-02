package updateprompt

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// Given distinct calls filling the memory limit up to less than one more of them
// When another such call, a smaller new call that fits and a repeat of a known
// call are recorded
// Then the big new one is dropped, while the small one and the known one count
func TestRecordDropsNewCallsWhenFull(t *testing.T) {
	gateway := newFakeGateway(t)
	client := newTestClient(gateway)

	filled := fillMemory(client)
	client.Record(bigCall(filled))
	client.Record(Call{Method: "GET", Host: "h", Route: "/new", Time: testTime})
	client.Record(bigCall(0))

	expectStats(t, client, Stats{Counted: uint64(filled) + 2, Dropped: 1})
}

// Given a full memory, queued after a flush that couldn't send it
// When another distinct call is recorded
// Then it is dropped, since the queued reports are still in memory
func TestRecordCountsQueuedReportsAgainstTheLimit(t *testing.T) {
	gateway := newFakeGateway(t)
	// The first batch's answer is held back until the flush gives up
	gateway.answer(fakeAnswer{status: http.StatusAccepted, delay: time.Minute})
	client := newTestClient(gateway)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		defer cancel()
		_ = client.Close(ctx)
	})
	filled := fillMemory(client)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := client.Flush(ctx); err == nil {
		t.Fatal("Expected the flush to fail")
	}

	client.Record(bigCall(filled))

	expectStats(t, client, Stats{Counted: uint64(filled), Dropped: 1})
}

// Given a full memory whose batches are accepted, or refused with 400
// When it is flushed and another distinct call is recorded
// Then the batches' bytes are released, so the new call counts
func TestRecordReleasesBatchesOnceDone(t *testing.T) {
	for name, status := range map[string]int{"accepted": http.StatusAccepted, "refused": http.StatusBadRequest} {
		t.Run(name, func(t *testing.T) {
			gateway := newFakeGateway(t)
			for range 20 {
				gateway.answer(fakeAnswer{status: status})
			}
			client := newTestClient(gateway)
			filled := fillMemory(client)
			flush(t, client)
			if got := pendingBytes(client); got != 0 {
				t.Fatalf("Expected no pending bytes after the flush, got %d", got)
			}

			client.Record(bigCall(filled))

			if got := client.Stats(); got.Counted != uint64(filled)+1 {
				t.Errorf("Expected the new call to count, got %+v", got)
			}
		})
	}
}

// Given calls counting and batches waiting that Close couldn't send
// When Close gives up
// Then their bytes are released along with them
func TestCloseReleasesWhatItDrops(t *testing.T) {
	gateway := newFakeGateway(t)
	gateway.answer(fakeAnswer{status: http.StatusAccepted, delay: time.Minute})
	client := newTestClient(gateway)
	client.Record(bigCall(0))
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := client.Flush(ctx); err == nil {
		t.Fatal("Expected the flush to fail")
	}
	client.Record(bigCall(1))

	closeCtx, closeCancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer closeCancel()
	_ = client.Close(closeCtx)

	if got := pendingBytes(client); got != 0 {
		t.Errorf("Expected no pending bytes after Close, got %d", got)
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// bigCallConsumerBytes makes each bigCall cost about 1 KB of the memory limit
const bigCallConsumerBytes = 1000

// bigCall returns the i-th of distinct calls that each cost the same
func bigCall(i int) Call {
	return Call{Method: "GET", Host: "h", Route: "/r", Consumer: fmt.Sprintf("%0*d", bigCallConsumerBytes, i),
		Time: testTime}
}

// fillMemory records distinct big calls until another one wouldn't fit, and
// returns how many it recorded
func fillMemory(client *Client) int {
	cost := len("GET") + len("h") + len("/r") + bigCallConsumerBytes + reportOverhead
	filled := maxPendingBytes / cost
	for i := range filled {
		client.Record(bigCall(i))
	}
	return filled
}

// pendingBytes returns the client's pendingBytes
func pendingBytes(client *Client) int {
	client.mu.Lock()
	defer client.mu.Unlock()
	return client.pendingBytes
}
