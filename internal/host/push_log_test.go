package host

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestPushLogGlobalSeqReplayAndOverflow(t *testing.T) {
	log := newPushLog(3)
	p1 := log.record(Push{Kind: "meta", ConversationID: "c1"})
	p2 := log.record(Push{Kind: "live", ConversationID: "c1"})
	p3 := log.record(Push{Kind: "meta", ConversationID: "c2"})
	if p1.Seq != 1 || p2.Seq != 2 || p3.Seq != 3 {
		t.Fatalf("unexpected seqs: %d %d %d", p1.Seq, p2.Seq, p3.Seq)
	}
	if p1.PushEpoch == "" || p1.PushEpoch != p3.PushEpoch {
		t.Fatalf("expected shared non-empty pushEpoch")
	}

	// Normal catch-up afterSeq=1 -> gets seq 2 and 3.
	rep := log.replay(1, p1.PushEpoch)
	if rep.Truncated || len(rep.Pushes) != 2 || rep.Pushes[0].Seq != 2 || rep.Pushes[1].Seq != 3 {
		t.Fatalf("unexpected replay afterSeq=1: %+v", rep)
	}

	// Epoch mismatch -> Truncated.
	repMismatch := log.replay(2, "wrong-epoch")
	if !repMismatch.Truncated {
		t.Fatalf("expected Truncated on epoch mismatch: %+v", repMismatch)
	}

	// Evict seq 1 and 2 by pushing 2 more entries (capacity=3 -> retains 3,4,5).
	log.record(Push{Kind: "live", ConversationID: "c2"})
	log.record(Push{Kind: "meta", ConversationID: "c3"})

	// afterSeq=1 fell behind oldestSeq=3 -> Truncated.
	repOverflow := log.replay(1, p1.PushEpoch)
	if !repOverflow.Truncated {
		t.Fatalf("expected Truncated when afterSeq fell off buffer: %+v", repOverflow)
	}
	// afterSeq=2 is immediately before oldestSeq=3 -> contiguous replay of 3,4,5!
	repExactEdge := log.replay(2, p1.PushEpoch)
	if repExactEdge.Truncated || len(repExactEdge.Pushes) != 3 || repExactEdge.Pushes[0].Seq != 3 {
		t.Fatalf("expected contiguous replay from edge afterSeq=2: %+v", repExactEdge)
	}
}

func TestHubSSEReplayAfterSeqAndResetOnOverflow(t *testing.T) {
	hub := NewHub()
	hub.log = newPushLog(4)

	// Push 2 events BEFORE any SSE client connects (or while disconnected).
	hub.Push(Push{Kind: "meta", ConversationID: "c1"})
	hub.Push(Push{Kind: "live", ConversationID: "c1"})
	hub.Push(Push{Kind: "meta", ConversationID: "c2"})
	_, epoch := hub.log.cursor()

	handler := Handler(NewAPI(&Host{}), hub, fstest.MapFS{"index.html": {Data: []byte("ok")}}, "")
	srv := httptest.NewServer(handler)
	defer srv.Close()

	// Connect with afterSeq=1 -> must replay seq 2 and seq 3 with SSE id: headers.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/push?afterSeq=1&pushEpoch=%s", srv.URL, epoch), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	scanner := bufio.NewScanner(resp.Body)
	var got []Push
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			var p Push
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &p); err != nil {
				t.Fatalf("unmarshal sse push: %v", err)
			}
			got = append(got, p)
			if len(got) == 2 {
				cancel()
				break
			}
		}
	}
	if len(got) != 2 || got[0].Seq != 2 || got[1].Seq != 3 {
		t.Fatalf("expected replayed seq 2 and 3, got %+v", got)
	}

	// Connect with stale epoch -> must receive `event: reset`.
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	req2, _ := http.NewRequestWithContext(ctx2, http.MethodGet, fmt.Sprintf("%s/api/push?afterSeq=1&pushEpoch=stale", srv.URL), nil)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()

	scanner2 := bufio.NewScanner(resp2.Body)
	sawReset := false
	for scanner2.Scan() {
		if scanner2.Text() == "event: reset" {
			sawReset = true
			cancel2()
			break
		}
	}
	if !sawReset {
		t.Fatal("expected SSE event: reset when pushEpoch is stale")
	}
}
