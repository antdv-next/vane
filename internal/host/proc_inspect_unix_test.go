//go:build !windows

package host

import (
	"reflect"
	"testing"
)

func TestParsePsElapsedAndOutput(t *testing.T) {
	if got := parsePsElapsed("45"); got != 45 {
		t.Fatalf("parsePsElapsed(45) = %d, want 45", got)
	}
	if got := parsePsElapsed("03:15"); got != 195 {
		t.Fatalf("parsePsElapsed(03:15) = %d, want 195", got)
	}
	if got := parsePsElapsed("01:02:03"); got != 3723 {
		t.Fatalf("parsePsElapsed(01:02:03) = %d, want 3723", got)
	}
	if got := parsePsElapsed("2-01:00:05"); got != 2*86400+3605 {
		t.Fatalf("parsePsElapsed(2-01:00:05) = %d", got)
	}

	raw := []byte("  123   100   1.2  40960  02:10 /usr/local/bin/node server.js --port 5173\n")
	rows := parsePsOutput(raw)
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	r := rows[0]
	if r.PID != 123 || r.PPID != 100 || r.MemoryKB != 40960 || r.ElapsedSec != 130 || r.Name != "node" {
		t.Fatalf("unexpected parsed row: %+v", r)
	}
}

func TestParseLsofPorts(t *testing.T) {
	raw := []byte("p301\nn*:5173\nn127.0.0.1:5173\nn[::1]:4311\np401\nn127.0.0.1:8080\n")
	got := parseLsofPorts(raw)
	want := map[int][]int{
		301: {4311, 5173},
		401: {8080},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseLsofPorts = %#v, want %#v", got, want)
	}
}

func TestParseSsPorts(t *testing.T) {
	raw := []byte(`State  Recv-Q Send-Q Local Address:Port Peer Address:Port Process
LISTEN 0      511    127.0.0.1:5173     0.0.0.0:*         users:(("node",pid=301,fd=21))
LISTEN 0      511    [::1]:4311         [::]:*            users:(("vite",pid=301,fd=22))
LISTEN 0      128    0.0.0.0:9000       0.0.0.0:*         users:(("other",pid=999,fd=9))
`)
	got := parseSsPorts(raw, map[int]bool{301: true})
	want := map[int][]int{301: {4311, 5173}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseSsPorts = %#v, want %#v", got, want)
	}
}
