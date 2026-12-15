import { beforeEach, describe, expect, it } from "vitest";
import {
  closeAllPanelTabs,
  closePanelTab,
  ensureVisibleTabForMode,
  getActivePanelTab,
  getVisiblePanelTabs,
  openNewTab,
  openSingletonTab,
  openTerminalTab,
  resetWorkspaceTabsForTest,
  selectPanelTab,
  syncFileTabsWithEditor,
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

  it("synchronizes docked file tabs in-place for open, preview replacement, rename, delete, and mode switch", () => {
    // Open first file from blank new tab -> replaces new tab
    syncFileTabsWithEditor(["src/a.ts"], "src/a.ts", {
      activateActive: true,
      replaceActiveNewTab: true,
    });
    expect(workspaceTabs.tabs.map((t) => `${t.kind}:${t.filePath}`)).toEqual(["file:src/a.ts"]);

    // Preview replacement (single removed + single added) swaps in-place
    const tabIdBefore = workspaceTabs.tabs[0].id;
    syncFileTabsWithEditor(["src/b.ts"], "src/b.ts", { activateActive: true });
    expect(workspaceTabs.tabs[0].id).toBe(tabIdBefore);
    expect(workspaceTabs.tabs[0].filePath).toBe("src/b.ts");

    // Open second file + keep tools alongside
    openSingletonTab("files");
    syncFileTabsWithEditor(["src/b.ts", "src/c.ts"], "src/c.ts", { activateActive: true });
    expect(workspaceTabs.tabs.map((t) => `${t.kind}:${t.filePath ?? ""}`)).toEqual([
      "file:src/b.ts",
      "files:",
      "file:src/c.ts",
    ]);
    expect(getActivePanelTab()?.filePath).toBe("src/c.ts");

    // Switching to floating mode clears file tabs while keeping tool tabs
    selectPanelTab(workspaceTabs.tabs[2].id);
    syncFileTabsWithEditor([], null);
    expect(workspaceTabs.tabs.map((t) => t.kind)).toEqual(["files"]);
    expect(getActivePanelTab()?.kind).toBe("files");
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
});
