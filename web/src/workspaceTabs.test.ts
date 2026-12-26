import { beforeEach, describe, expect, it } from "vitest";
import {
  closeAllPanelTabs,
  closePanelTab,
  ensureVisibleTabForMode,
  focusTerminalTabByTermId,
  getActivePanelTab,
  getVisiblePanelTabs,
  openNewTab,
  openSingletonTab,
  openTerminalTab,
  resetWorkspaceTabsForTest,
  showFilesTab,
  updateTerminalTabMeta,
  workspaceTabs,
} from "./workspaceTabs";

describe("workspaceTabs", () => {
  beforeEach(() => {
    resetWorkspaceTabsForTest();
  });

  it("always keeps at least one new tab after closing the last tab", () => {
    expect(workspaceTabs.tabs).toHaveLength(1);
    expect(workspaceTabs.tabs[0].kind).toBe("new");

    const firstId = workspaceTabs.tabs[0].id;
    closePanelTab(firstId);
    expect(workspaceTabs.tabs).toHaveLength(1);
    expect(workspaceTabs.tabs[0].kind).toBe("new");
    expect(workspaceTabs.activeId).toBe(workspaceTabs.tabs[0].id);

    openSingletonTab("files", workspaceTabs.activeId);
    openSingletonTab("changes");
    closeAllPanelTabs();
    expect(workspaceTabs.tabs).toHaveLength(1);
    expect(workspaceTabs.tabs[0].kind).toBe("new");
  });

  it("replaces a blank new tab in-place for singletons and reuses existing singletons", () => {
    const blankId = workspaceTabs.activeId;
    const filesTab = openSingletonTab("files", blankId);
    expect(workspaceTabs.tabs.map((t) => t.kind)).toEqual(["files"]);
    expect(workspaceTabs.activeId).toBe(filesTab.id);

    const newTab = openNewTab();
    expect(workspaceTabs.tabs.map((t) => t.kind)).toEqual(["files", "new"]);
    expect(workspaceTabs.activeId).toBe(newTab.id);

    // Re-opening files from the blank new tab reuses the existing files tab and drops the blank new tab.
    const reused = openSingletonTab("files", newTab.id);
    expect(reused.id).toBe(filesTab.id);
    expect(workspaceTabs.tabs.map((t) => t.kind)).toEqual(["files"]);
    expect(workspaceTabs.activeId).toBe(filesTab.id);
  });

  it("keeps notifications as a reusable singleton module visible in every nav mode", () => {
    const blankId = workspaceTabs.activeId;
    const notif = openSingletonTab("notifications", blankId);
    expect(workspaceTabs.tabs.map((t) => t.kind)).toEqual(["notifications"]);
    expect(workspaceTabs.activeId).toBe(notif.id);

    const newTab = openNewTab();
    const reused = openSingletonTab("notifications", newTab.id);
    expect(reused.id).toBe(notif.id);
    expect(workspaceTabs.tabs.map((t) => t.kind)).toEqual(["notifications"]);
    expect(workspaceTabs.activeId).toBe(notif.id);

    for (const mode of ["chat", "bot", "space"] as const) {
      expect(getVisiblePanelTabs(mode).map((t) => t.kind)).toContain("notifications");
    }
  });

  it("keeps overview as a reusable singleton module visible in every nav mode", () => {
    const blankId = workspaceTabs.activeId;
    const ov = openSingletonTab("overview", blankId);
    expect(workspaceTabs.tabs.map((t) => t.kind)).toEqual(["overview"]);
    expect(workspaceTabs.activeId).toBe(ov.id);
    expect(openSingletonTab("overview").id).toBe(ov.id);

    for (const mode of ["chat", "bot", "space"] as const) {
      expect(getVisiblePanelTabs(mode).map((t) => t.kind)).toContain("overview");
    }
  });

  it("focuses terminal tabs by host termId", () => {
    const t1 = openTerminalTab("/repo/a", workspaceTabs.activeId);
    updateTerminalTabMeta(t1.id, { termId: "term-a" });
    const t2 = openTerminalTab("/repo/b");
    updateTerminalTabMeta(t2.id, { termId: "term-b" });
    expect(workspaceTabs.activeId).toBe(t2.id);

    expect(focusTerminalTabByTermId("term-a")).toBe(true);
    expect(workspaceTabs.activeId).toBe(t1.id);
    expect(focusTerminalTabByTermId("term-missing")).toBe(false);
  });

  it("keeps btw as a chat-only singleton module", () => {
    const blankId = workspaceTabs.activeId;
    const btw = openSingletonTab("btw", blankId);
    expect(workspaceTabs.tabs.map((t) => t.kind)).toEqual(["btw"]);
    expect(workspaceTabs.activeId).toBe(btw.id);
    expect(openSingletonTab("btw").id).toBe(btw.id);
    expect(getVisiblePanelTabs("chat").map((t) => t.kind)).toContain("btw");
    expect(getVisiblePanelTabs("bot").map((t) => t.kind)).not.toContain("btw");
    expect(getVisiblePanelTabs("space").map((t) => t.kind)).not.toContain("btw");
  });

  it("hides changes tab in space mode", () => {
    openSingletonTab("changes", workspaceTabs.activeId);
    expect(getVisiblePanelTabs("chat").map((t) => t.kind)).toContain("changes");
    expect(getVisiblePanelTabs("bot").map((t) => t.kind)).toContain("changes");
    expect(getVisiblePanelTabs("space").map((t) => t.kind)).not.toContain("changes");
  });

  it("does not stack duplicate new tabs when clicking + while already on a new tab", () => {
    const initial = workspaceTabs.tabs[0];
    const seqBefore = workspaceTabs.newTabFocusSeq;
    const again = openNewTab();
    expect(again.id).toBe(initial.id);
    expect(workspaceTabs.tabs).toHaveLength(1);
    expect(workspaceTabs.newTabFocusSeq).toBe(seqBefore + 1);
  });

  it("supports multiple top-level terminal tabs with per-tab working directories", () => {
    const t1 = openTerminalTab("/repo/project-a", workspaceTabs.activeId);
    expect(workspaceTabs.tabs).toHaveLength(1);
    expect(t1.termCwd).toBe("/repo/project-a");
    expect(t1.termTitle).toBe("project-a");

    const t2 = openTerminalTab("/repo/project-b");
    expect(workspaceTabs.tabs).toHaveLength(2);
    expect(t2.id).not.toBe(t1.id);
    expect(t2.termCwd).toBe("/repo/project-b");
    expect(workspaceTabs.activeId).toBe(t2.id);

    updateTerminalTabMeta(t1.id, { shell: "zsh", exited: true });
    expect(workspaceTabs.tabs[0].termShell).toBe("zsh");
    expect(workspaceTabs.tabs[0].termExited).toBe(true);
  });

  it("shows the Files module in place of a blank new tab without adding document tabs", () => {
    showFilesTab();
    expect(workspaceTabs.tabs.map((t) => t.kind)).toEqual(["files"]);
    expect(getActivePanelTab()?.kind).toBe("files");

    // Re-showing it is a no-op and never adds per-file tabs.
    showFilesTab();
    expect(workspaceTabs.tabs.map((t) => t.kind)).toEqual(["files"]);
  });

  it("ensures at least one visible tab when stored or remaining tabs belong to another mode", () => {
    // Only a botPanel tab was persisted, then the panel opens in chat mode.
    resetWorkspaceTabsForTest(["botPanel"]);
    expect(getVisiblePanelTabs("chat")).toHaveLength(0);

    const ensured = ensureVisibleTabForMode("chat", { preferBotPanel: true });
    expect(ensured.kind).toBe("new");
    expect(getVisiblePanelTabs("chat")).toHaveLength(1);
    expect(workspaceTabs.activeId).toBe(ensured.id);

    // Closing the last visible tab while botPanel remains hidden must still leave a visible tab.
    closePanelTab(ensured.id);
    expect(getVisiblePanelTabs("chat")).toHaveLength(0);
    const recovered = ensureVisibleTabForMode("chat");
    expect(recovered.kind).toBe("new");
    expect(getVisiblePanelTabs("chat")).toHaveLength(1);
    expect(workspaceTabs.activeId).toBe(recovered.id);

    // Switching into bot mode promotes the blank new tab to botPanel, while opening + inside bot mode stays on new.
    const botTab = ensureVisibleTabForMode("bot", { preferBotPanel: true });
    expect(botTab.kind).toBe("botPanel");
    const extraNew = openNewTab();
    expect(ensureVisibleTabForMode("bot").id).toBe(extraNew.id);
  });

  it("keeps the trajectory tab visible in chat and bot modes and hidden in space mode", () => {
    const tab = openSingletonTab("trajectory", workspaceTabs.activeId);
    expect(getVisiblePanelTabs("chat").map((t) => t.kind)).toEqual(["trajectory"]);
    expect(getVisiblePanelTabs("bot").map((t) => t.kind)).toEqual(["trajectory"]);
    expect(getVisiblePanelTabs("space")).toHaveLength(0);
    expect(ensureVisibleTabForMode("chat").id).toBe(tab.id);
    expect(ensureVisibleTabForMode("bot").id).toBe(tab.id);
  });
});
