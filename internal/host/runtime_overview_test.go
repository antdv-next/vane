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
		{PID: 99, PPID: 1},    // unrelated external process
		{PID: 100, PPID: 1},   // host self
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

	if err := api.KillRuntimeProcess(context.Background(), os.Getpid(), false, ""); err == nil {
		t.Fatalf("expected KillRuntimeProcess to reject host self PID")
	}
	if err := api.KillRuntimeProcess(context.Background(), 1, false, ""); err == nil {
		t.Fatalf("expected KillRuntimeProcess to reject PID 1")
	}
}

func TestParseWindowsProcessJSONWithUTF8AndBOM(t *testing.T) {
	// Include UTF-8 BOM + Chinese characters (including "誠", whose GBK second byte is 0x5C).
	raw := append([]byte{0xEF, 0xBB, 0xBF}, []byte(`[{"ProcessId":301,"ParentProcessId":300,"Name":"誠n.exe","CommandLine":"C:\\用户\\誠n.exe --port 5173","WorkingSetSize":2097152,"StartUnix":1700000000}]`)...)
	rows, err := parseWindowsProcessJSON(raw, 1700000045)
	if err != nil {
		t.Fatalf("parseWindowsProcessJSON failed: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	r := rows[0]
	if r.PID != 301 || r.PPID != 300 || r.MemoryKB != 2048 || r.ElapsedSec != 45 || r.StartedAtUnix != 1700000000 || r.Name != "誠n.exe" {
		t.Fatalf("unexpected Windows process row: %+v", r)
	}

	// Single-object JSON (when CIM returns 1 process) must also parse cleanly.
	single := []byte(`{"ProcessId":401,"ParentProcessId":400,"Name":"node.exe","CommandLine":"","WorkingSetSize":1024,"StartUnix":1700000040}`)
	singleRows, err := parseWindowsProcessJSON(single, 1700000045)
	if err != nil || len(singleRows) != 1 || singleRows[0].Command != "node.exe" || singleRows[0].ElapsedSec != 5 {
		t.Fatalf("unexpected single-object parse: rows=%+v err=%v", singleRows, err)
	}
}

func TestWindowsPIDReuseBreaksFalseParentChildLink(t *testing.T) {
	// Simulate PID reuse: unrelated process 999 started at t=100 with stale PPID=300;
	// new adapter PID=300 started much later at t=500.
	rows := []osProcessRow{
		{PID: 100, PPID: 1, StartedAtUnix: 50, Name: "vane", Command: "vane"},
		{PID: 200, PPID: 100, StartedAtUnix: 400, Name: "node", Command: "node sidecar.mjs"},
		{PID: 300, PPID: 200, StartedAtUnix: 500, Name: "claude-acp", Command: "claude-code-acp"},
		{PID: 301, PPID: 300, StartedAtUnix: 510, Name: "vite", Command: "vite --port 5173"},
		{PID: 999, PPID: 300, StartedAtUnix: 100, Name: "unrelated", Command: "unrelated.exe"},
	}
	adapters := []RuntimeAdapter{
		{Key: "claude::/repo", AgentID: "claude-code", PID: 300, Users: 1, SessionKeys: []string{"c1"}},
	}

	procs, _, _ := buildManagedProcesses(rows, 200, adapters, nil, 100)
	for _, p := range procs {
		if p.PID == 999 {
			t.Fatalf("PID-reused unrelated process 999 must not appear in managed processes: %+v", p)
		}
	}
	if isManagedDescendantPIDWithProtected(rows, 999, 200, []int{300}, nil, 100) {
		t.Fatalf("PID-reused unrelated process 999 must be rejected by isManagedDescendantPID")
	}
	if isManagedDescendantPIDWithProtected(rows, 300, 200, []int{300}, nil, 100) {
		t.Fatalf("adapter root PID 300 must be rejected by isManagedDescendantPIDWithProtected")
	}
	if !isManagedDescendantPIDWithProtected(rows, 301, 200, []int{300}, nil, 100) {
		t.Fatalf("real child PID 301 must be allowed")
	}
}

func TestCollectDescendantPIDs(t *testing.T) {
	rows := []osProcessRow{
		{PID: 200, PPID: 100, StartedAtUnix: 100},
		{PID: 300, PPID: 200, StartedAtUnix: 110}, // adapter root
		{PID: 301, PPID: 300, StartedAtUnix: 120}, // wrapper sh -c
		{PID: 302, PPID: 301, StartedAtUnix: 121}, // pnpm
		{PID: 303, PPID: 302, StartedAtUnix: 122}, // vite dev server
		{PID: 999, PPID: 301, StartedAtUnix: 50},  // stale PID reuse
	}
	got := collectDescendantPIDs(rows, 301, map[int]bool{100: true, 200: true, 300: true})
	// Deepest descendants first, target last, excluding PID-reused 999.
	if len(got) != 3 || got[0] != 303 || got[1] != 302 || got[2] != 301 {
		t.Fatalf("collectDescendantPIDs = %v, want [303 302 301]", got)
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

func TestValidateKillTargetWhenAdapterStatusUnavailable(t *testing.T) {
	rows := []osProcessRow{
		{PID: 100, PPID: 1, StartedAtUnix: 50, Name: "vane", Command: "vane"},
		{PID: 200, PPID: 100, StartedAtUnix: 100, Name: "node", Command: "node sidecar.mjs"},
		{PID: 300, PPID: 200, StartedAtUnix: 110, Name: "claude-acp", Command: "claude-code-acp"},
		{PID: 301, PPID: 300, StartedAtUnix: 120, Name: "vite", Command: "vite --port 5173"},
		{PID: 400, PPID: 100, StartedAtUnix: 105, Name: "zsh", Command: "/bin/zsh -l"},
		{PID: 401, PPID: 400, StartedAtUnix: 130, Name: "go", Command: "go test ./..."},
		{PID: 999, PPID: 1, StartedAtUnix: 60, Name: "unrelated", Command: "unrelated"},
	}

	// When runtime_status failed, sidecar subtree targets (including unknown adapter roots) must be rejected.
	if err := validateKillTarget(rows, 300, 200, nil, []int{400}, 100, true, "claude-code-acp"); err == nil {
		t.Fatalf("expected adapter root under sidecar to be rejected when adapter status is unavailable")
	}
	if err := validateKillTarget(rows, 301, 200, nil, []int{400}, 100, true, "vite --port 5173"); err == nil {
		t.Fatalf("expected sidecar descendant to be rejected when adapter status is unavailable")
	}
	// Built-in terminal child remains killable even if sidecar RPC timed out.
	if err := validateKillTarget(rows, 401, 200, nil, []int{400}, 100, true, "go test ./..."); err != nil {
		t.Fatalf("expected terminal child to stay killable when adapter status is unavailable, got: %v", err)
	}
	// Unrelated process is still rejected.
	if err := validateKillTarget(rows, 999, 200, nil, []int{400}, 100, true, "unrelated"); err == nil {
		t.Fatalf("expected unrelated process to be rejected")
	}

	// When sidecar runtime_status fails in overview snapshot, sidecar children are omitted
	// so adapter roots are not listed as killable generic processes, while terminal children stay visible.
	terminals := []RuntimeTerminal{{ID: "term-1", Cwd: "/repo", Shell: "zsh", PID: 400}}
	procs, _, _ := buildManagedProcessesWithOptions(rows, 200, nil, terminals, 100, false)
	if len(procs) != 1 || procs[0].PID != 401 || procs[0].OwnerKind != "terminal" {
		t.Fatalf("expected only terminal child 401 when sidecar status failed, got %+v", procs)
	}
}
