package host

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func probeModelValue(t *testing.T, opts []any) string {
	t.Helper()
	if len(opts) != 1 {
		t.Fatalf("configOptions = %#v, want one option", opts)
	}
	opt, ok := opts[0].(map[string]any)
	if !ok {
		t.Fatalf("configOption = %#v, want object", opts[0])
	}
	value, _ := opt["currentValue"].(string)
	return value
}

func TestProbeAgentCachesCoalescesAndRefreshes(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{}, 4)
	release := make(chan struct{})
	h, _, _ := newFakeSidecarHost(t, false, func(_ *Host, method string, _ map[string]any) any {
		if method != "probe" {
			return map[string]any{}
		}
		n := calls.Add(1)
		if n == 1 {
			entered <- struct{}{}
			<-release
		}
		return map[string]any{
			"configOptions": []any{map[string]any{"id": "model", "currentValue": fmt.Sprintf("m%d", n)}},
		}
	})

	type probeResult struct {
		opts []any
		err  error
	}
	results := make(chan probeResult, 2)
	go func() {
		opts, err := h.probeAgent(context.Background(), "codex", "", false)
		results <- probeResult{opts, err}
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first probe did not reach sidecar")
	}

	secondReady := make(chan struct{})
	go func() {
		close(secondReady)
		opts, err := h.probeAgent(context.Background(), "codex", "", false)
		results <- probeResult{opts, err}
	}()
	<-secondReady
	time.Sleep(20 * time.Millisecond)

	close(release)
	for i := 0; i < 2; i++ {
		select {
		case res := <-results:
			if res.err != nil {
				t.Fatalf("probe %d: %v", i, res.err)
			}
			if got := probeModelValue(t, res.opts); got != "m1" {
				t.Fatalf("probe %d value = %q, want m1", i, got)
			}
		case <-time.After(time.Second):
			t.Fatalf("probe %d did not return", i)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("coalesced probe calls = %d, want 1", got)
	}

	// A repeat probe hits the in-memory cache.
	opts, err := h.probeAgent(context.Background(), "codex", "", false)
	if err != nil {
		t.Fatalf("cached probe: %v", err)
	}
	if got := probeModelValue(t, opts); got != "m1" {
		t.Fatalf("cached value = %q, want m1", got)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls after cache hit = %d, want 1", got)
	}

	// Expired entries are refreshed.
	h.probeMu.Lock()
	for key, entry := range h.probeCache {
		entry.at = time.Now().Add(-probeCacheTTL - time.Second)
		h.probeCache[key] = entry
	}
	h.probeMu.Unlock()
	opts, err = h.probeAgent(context.Background(), "codex", "", false)
	if err != nil {
		t.Fatalf("expired probe: %v", err)
	}
	if got := probeModelValue(t, opts); got != "m2" {
		t.Fatalf("expired value = %q, want m2", got)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("calls after expiry = %d, want 2", got)
	}

	// Explicit refresh bypasses the cache and replaces it with the new result.
	opts, err = h.probeAgent(context.Background(), "codex", "", true)
	if err != nil {
		t.Fatalf("refresh probe: %v", err)
	}
	if got := probeModelValue(t, opts); got != "m3" {
		t.Fatalf("refresh value = %q, want m3", got)
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("calls after refresh = %d, want 3", got)
	}
	opts, err = h.probeAgent(context.Background(), "codex", "", false)
	if err != nil {
		t.Fatalf("post-refresh cached probe: %v", err)
	}
	if got := probeModelValue(t, opts); got != "m3" {
		t.Fatalf("post-refresh cached value = %q, want m3", got)
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("calls after post-refresh cache hit = %d, want 3", got)
	}
}

func TestProbeAgentInvalidationSkipsStaleFlightCacheWrite(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	h, _, _ := newFakeSidecarHost(t, false, func(_ *Host, method string, _ map[string]any) any {
		if method != "probe" {
			return map[string]any{}
		}
		n := calls.Add(1)
		if n == 1 {
			close(entered)
			<-release
		}
		return map[string]any{
			"configOptions": []any{map[string]any{"id": "model", "currentValue": fmt.Sprintf("m%d", n)}},
		}
	})

	firstDone := make(chan error, 1)
	go func() {
		opts, err := h.probeAgent(context.Background(), "codex", "", false)
		if err == nil && probeModelValue(t, opts) != "m1" {
			t.Errorf("first probe returned unexpected value")
		}
		firstDone <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("probe did not reach sidecar")
	}

	// Simulate an agent config change while the old probe is in flight.
	h.invalidateAgentProbes("codex")
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first probe: %v", err)
	}

	// The stale result must not have been cached.
	opts, err := h.probeAgent(context.Background(), "codex", "", false)
	if err != nil {
		t.Fatalf("second probe: %v", err)
	}
	if got := probeModelValue(t, opts); got != "m2" {
		t.Fatalf("second value = %q, want m2", got)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("calls after invalidation = %d, want 2", got)
	}

	h.invalidateAgentProbes("codex")
	opts, err = h.probeAgent(context.Background(), "codex", "", false)
	if err != nil {
		t.Fatalf("third probe: %v", err)
	}
	if got := probeModelValue(t, opts); got != "m3" {
		t.Fatalf("third value = %q, want m3", got)
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("calls after second invalidation = %d, want 3", got)
	}
}

func TestProbeAgentInvalidationDoesNotJoinStaleFlight(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	released := false
	releaseFlight := func() {
		if released {
			return
		}
		released = true
		close(release)
	}
	defer releaseFlight()

	h, _, _ := newFakeSidecarHost(t, false, func(_ *Host, method string, _ map[string]any) any {
		if method != "probe" {
			return map[string]any{}
		}
		n := calls.Add(1)
		if n == 1 {
			close(entered)
			<-release
		}
		return map[string]any{
			"configOptions": []any{map[string]any{"id": "model", "currentValue": fmt.Sprintf("m%d", n)}},
		}
	})

	type probeResult struct {
		opts []any
		err  error
	}
	firstDone := make(chan probeResult, 1)
	go func() {
		opts, err := h.probeAgent(context.Background(), "codex", "", false)
		firstDone <- probeResult{opts, err}
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first probe did not reach sidecar")
	}

	h.probeMu.Lock()
	var oldKey probeCacheKey
	var oldFlight *probeFlight
	for key, flight := range h.probeFlights {
		if key.agentID == "codex" {
			oldKey = key
			oldFlight = flight
		}
	}
	h.probeMu.Unlock()
	if oldFlight == nil {
		t.Fatal("first probe flight was not recorded")
	}

	h.invalidateAgentProbes("codex")
	secondDone := make(chan probeResult, 1)
	go func() {
		opts, err := h.probeAgent(context.Background(), "codex", "", false)
		secondDone <- probeResult{opts, err}
	}()

	deadline := time.Now().Add(time.Second)
	fresh := false
	for time.Now().Before(deadline) {
		h.probeMu.Lock()
		current := h.probeFlights[oldKey]
		h.probeMu.Unlock()
		if current != nil && current != oldFlight {
			fresh = true
			break
		}
		time.Sleep(time.Millisecond)
	}
	releaseFlight()
	if !fresh {
		t.Fatal("probe after invalidation joined the stale in-flight probe")
	}

	first := <-firstDone
	if first.err != nil {
		t.Fatalf("first probe: %v", first.err)
	}
	if got := probeModelValue(t, first.opts); got != "m1" {
		t.Fatalf("first value = %q, want m1", got)
	}
	second := <-secondDone
	if second.err != nil {
		t.Fatalf("second probe: %v", second.err)
	}
	if got := probeModelValue(t, second.opts); got != "m2" {
		t.Fatalf("second value = %q, want m2", got)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("probe calls = %d, want 2", got)
	}
}
