//go:build windows

package host

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWindowsJunctionCannotEscapeAllowRootsOrReachDataDir(t *testing.T) {
	h, dataDir := newDesktopTestHost(t)
	admin := NewAgentAdmin(h)
	allowedDir := t.TempDir()
	outsideDir := t.TempDir()

	if _, err := admin.SavePolicy(AgentAccessPolicy{
		Enabled:         true,
		AllowRoots:      []string{allowedDir},
		AllowedAgentIDs: []string{"claude-code"},
		PermissionMode:  agentPermissionPassthrough,
	}, false); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}

	escapeJunction := filepath.Join(allowedDir, "escape-junc")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", escapeJunction, outsideDir).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J escape failed: %v (%s)", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(escapeJunction) })
	if _, err := h.AgentAccess().ValidateCwd(escapeJunction); err == nil {
		t.Fatalf("expected Windows junction escaping AllowRoots to be rejected")
	}

	dataDirJunction := filepath.Join(allowedDir, "datadir-junc")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", dataDirJunction, dataDir).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J dataDir failed: %v (%s)", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(dataDirJunction) })
	if _, err := h.AgentAccess().ValidateCwd(dataDirJunction); err == nil {
		t.Fatalf("expected Windows junction targeting DataDir to be rejected")
	}
}
