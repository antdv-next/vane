package host

import (
	"context"
	"os"
	"testing"
)

func TestBuildManagedProcessesAttributionAndFiltering(t *testing.T) {
	rows := []osProcessRow{
		{PID: 1, PPID: 0, Name: "launchd", Command: "/sbin/launchd"},
		{PID: 50, PPID: 1, Name: "unrelated", Command: "/usr/bin/unrelated"},
		{PID: 100, PPID: 1, Name: "vane", Command: "/Applications/Vane.app/Contents/MacOS/vane"},
		{PID: 200, PPID: 100, Name: "node", Command: "node sidecar.mjs", MemoryKB: 40960, CPUPercent: 1.5},
		{PID: 201, PPID: 200, Name: "node", Command: "node sidecar.mjs --space-mcp", MemoryKB: 12000},
		{PID: 300, PPID: 200, Name: "claude-acp", Command: "claude-code-acp", MemoryKB: 81920, CPUPercent: 4.2, ElapsedSec: 90},
		{PID: 301, PPID: 300, Name: "vite", Command: "node ./node_modules/.bin/vite --port 5173", MemoryKB: 65536, ElapsedSec: 30},
		{PID: 302, PPID: 301, Name: "esbuild", Command: "esbuild --service", MemoryKB: 10240, ElapsedSec: 29},
		{PID: 400, PPID: 100, Name: "zsh", Command: "/bin/zsh -l", MemoryKB: 4096},
		{PID: 401, PPID: 400, Name: "go", Command: "go test ./...", MemoryKB: 32768, ElapsedSec: 12},
	}
	adapters := []RuntimeAdapter{
		{
			Key:         "claude-code::/repo::conv-1@0",
			AgentID:     "claude-code",
			AgentName:   "Claude Code",
			PID:         300,
			Users:       1,
			SessionKeys: []string{"conv-1"},
		},
	}
	terminals := []RuntimeTerminal{
		{
			ID:    "term-1",
			Cwd:   "/repo",
			Shell: "zsh",
			PID:   400,
		},
	}

	procs, sidecarMem, sidecarCPU := buildManagedProcesses(rows, 200, adapters, terminals, 100)
	if sidecarMem != 40960 || sidecarCPU != 1.5 {
		t.Fatalf("unexpected sidecar metrics: mem=%d cpu=%v", sidecarMem, sidecarCPU)
	}
	if adapters[0].MemoryKB != 81920 || adapters[0].ElapsedSec != 90 {
		t.Fatalf("expected adapter metrics populated from process table, got %+v", adapters[0])
	}

	byPID := map[int]RuntimeProcess{}
	for _, p := range procs {
		byPID[p.PID] = p
	}
	if _, leaked := byPID[50]; leaked {
		t.Fatalf("unrelated OS process 50 must not appear in managed processes")
	}
	if _, self := byPID[100]; self {
		t.Fatalf("host self PID 100 must not appear in managed processes")
	}
	if _, root := byPID[200]; root {
		t.Fatalf("sidecar root PID 200 must not appear as a child process")
	}
	if _, adapterRoot := byPID[300]; adapterRoot {
		t.Fatalf("adapter root PID 300 must not appear as a child process")
	}

	vite, ok := byPID[301]
	if !ok || vite.OwnerKind != "adapter" || vite.OwnerID != adapters[0].Key || vite.SessionKey != "conv-1" || vite.Internal {
		t.Fatalf("unexpected vite attribution: %+v", vite)
	}
	esbuild, ok := byPID[302]
	if !ok || esbuild.OwnerKind != "adapter" || esbuild.SessionKey != "conv-1" {
		t.Fatalf("grandchild of adapter should inherit adapter attribution, got %+v", esbuild)
	}
	goTest, ok := byPID[401]
	if !ok || goTest.OwnerKind != "terminal" || goTest.OwnerID != "term-1" || goTest.Internal {
		t.Fatalf("unexpected terminal child attribution: %+v", goTest)
	}
	mcp, ok := byPID[201]
	if !ok || mcp.OwnerKind != "sidecar" || !mcp.Internal {
		t.Fatalf("expected --space-mcp helper marked internal under sidecar, got %+v", mcp)
	}
}

func TestIsManagedDescendantPIDSecurityBoundary(t *testing.T) {
	rows := []osProcessRow{
		{PID: 1, PPID: 0},
		{PID: 99, PPID: 1},   // unrelated external process
		{PID: 100, PPID: 1},  // host self
		{PID: 200, PPID: 100}, // sidecar
		{PID: 300, PPID: 200}, // adapter
		{PID: 301, PPID: 300}, // child under adapter
		{PID: 400, PPID: 100}, // terminal shell
		{PID: 401, PPID: 400}, // child under terminal
	}

	cases := []struct {
		pid  int
		want bool
	}{
		{0, false},
		{1, false},
		{99, false},
		{100, false}, // host self
		{200, false}, // sidecar itself
		{300, true},  // adapter under sidecar
		{301, true},  // grandchild under sidecar
		{400, false}, // terminal root itself (use TermClose instead)
		{401, true},  // child under terminal
	}
	for _, tc := range cases {
		if got := isManagedDescendantPID(rows, tc.pid, 200, []int{400}, 100); got != tc.want {
			t.Errorf("isManagedDescendantPID(pid=%d) = %v, want %v", tc.pid, got, tc.want)
		}
	}
}

func TestRuntimeOverviewAndKillRejectsUnrelatedPID(t *testing.T) {
	h, _ := newTestSpaceHost(t)
	api := NewAPI(h)

	ov, err := api.RuntimeOverview(context.Background())
	if err != nil {
		t.Fatalf("RuntimeOverview failed: %v", err)
	}
	if ov.CapturedAt == 0 {
		t.Fatalf("expected non-zero CapturedAt")
	}
	if ov.Adapters == nil || ov.Terminals == nil || ov.Processes == nil {
		t.Fatalf("expected non-nil slices in RuntimeOverview: %+v", ov)
	}

	if err := api.KillRuntimeProcess(context.Background(), os.Getpid(), false); err == nil {
		t.Fatalf("expected KillRuntimeProcess to reject host self PID")
	}
	if err := api.KillRuntimeProcess(context.Background(), 1, false); err == nil {
		t.Fatalf("expected KillRuntimeProcess to reject PID 1")
	}
}

func TestParseNetstatListeningPorts(t *testing.T) {
	raw := []byte(`
Active Connections

  Proto  Local Address          Foreign Address        State           PID
  TCP    0.0.0.0:5173           0.0.0.0:0              LISTENING       301
  TCP    127.0.0.1:4311         0.0.0.0:0              LISTENING       301
  TCP    [::1]:5173             [::]:0                 LISTENING       301
  TCP    127.0.0.1:8080         0.0.0.0:0              ESTABLISHED     301
  TCP    0.0.0.0:9000           0.0.0.0:0              LISTENING       999
`)
	got := parseNetstatListeningPorts(raw, map[int]bool{301: true})
	if len(got) != 1 || len(got[301]) != 2 || got[301][0] != 4311 || got[301][1] != 5173 {
		t.Fatalf("unexpected netstat ports: %#v", got)
	}
}
