import { describe, expect, it } from "vitest";
import {
  effortTierOf,
  findModelOption,
  findThoughtOption,
  flattenModels,
  flattenThoughtOptions,
  mergeCachedConfigOption,
  resolveMemberInheritedModelLabel,
  resolveMemberInheritedThoughtLabel,
  resolveModelLabel,
  resolveThoughtLabel,
  resolveThoughtOption,
} from "./modelOptions";
import type { ConfigOption } from "./types";

describe("model and thought option alignment helpers", () => {
  const groupedModelOpt: ConfigOption = {
    id: "model",
    name: "Model",
    category: "model",
    type: "select",
    currentValue: "deepseek-v4.1-flash-sg",
    options: [
      {
        group: "deepseek",
        name: "DeepSeek",
        options: [
          { value: "deepseek-v4.1-flash", name: "Deepseek-V4.1-Flash", description: "x0.29 credits" },
          { value: "deepseek-v4.1-flash-sg", name: "Deepseek-V4.1-Flash", description: "x0.29 credits" },
        ],
      },
    ],
  };

  it("resolves grouped and disambiguated model labels identically to Chat", () => {
    const flat = flattenModels(groupedModelOpt);
    expect(flat.map((m) => m.label)).toEqual([
      "Deepseek-V4.1-Flash · DeepSeek",
      "Deepseek-V4.1-Flash · DeepSeek-sg",
    ]);
    expect(resolveModelLabel(groupedModelOpt, "deepseek-v4.1-flash-sg")).toBe(
      "Deepseek-V4.1-Flash · DeepSeek-sg",
    );
    expect(resolveModelLabel(groupedModelOpt, "deepseek-v4.1-flash")).toBe(
      "Deepseek-V4.1-Flash · DeepSeek",
    );
  });

  it("replaces refreshed catalogs rather than keeping removed configured models", () => {
    const refreshed: ConfigOption = {
      ...groupedModelOpt,
      currentValue: "replacement",
      options: [{ value: "replacement", name: "Replacement" }],
    };
    const merged = mergeCachedConfigOption(groupedModelOpt, refreshed, true);
    expect(flattenModels(merged).map((m) => m.value)).toEqual(["replacement"]);
    expect(flattenModels(merged).some((m) => m.value === groupedModelOpt.currentValue)).toBe(false);
    expect(flattenModels(null)).toEqual([]);
    expect(flattenModels({ ...refreshed, options: [] })).toEqual([]);
  });

  it("finds and flattens thought_level options with Chat-aligned fallbacks", () => {
    const thoughtOpt: ConfigOption = {
      id: "reasoning_effort",
      name: "Reasoning Effort",
      category: "thought_level",
      type: "select",
      currentValue: "high",
      options: [
        { value: "low", name: "Low" },
        { value: "medium", name: "Medium" },
        { value: "high", name: "High" },
        { value: "xhigh", name: "Extra High" },
      ],
    };

    expect(findThoughtOption([groupedModelOpt, thoughtOpt])?.id).toBe("reasoning_effort");
    expect(flattenThoughtOptions(thoughtOpt).map((o) => o.value)).toEqual(["low", "medium", "high", "xhigh"]);
    expect(flattenThoughtOptions(null).map((o) => o.value)).toEqual(["low", "medium", "high", "xhigh", "max"]);
    expect(resolveThoughtLabel(thoughtOpt, "xhigh")).toBe("Extra High");
    expect(effortTierOf("xhigh")).toBe("xhigh");
    expect(effortTierOf("max")).toBe("max");
  });

  it("does not offer cached effort levels when the live model has no effort knob", () => {
    const cached: ConfigOption = {
      id: "effort",
      name: "Effort",
      category: "thought_level",
      type: "select",
      currentValue: "high",
      options: [{ value: "high", name: "High" }],
    };
    // The session reports options but no thought level: the current model has
    // no effort knob, so another model's cached levels must not be offered.
    expect(resolveThoughtOption([groupedModelOpt], cached, true)).toBeNull();
    // Before the session loads its options, the cached levels stand in.
    expect(resolveThoughtOption([], cached, true)?.id).toBe("effort");
    expect(resolveThoughtOption(undefined, cached, false)?.id).toBe("effort");
    expect(resolveThoughtOption([groupedModelOpt, cached], cached, true)?.id).toBe("effort");
  });

  it("does not inherit the old Agent's model/thought labels when a space overrides the Agent", () => {
    const oldModelOpt: ConfigOption = {
      id: "model",
      name: "Model",
      category: "model",
      type: "select",
      currentValue: "old-model",
      options: [
        { value: "old-model", name: "Old Model" },
        { value: "shared-model", name: "Shared Model" },
      ],
    };
    const oldThoughtOpt: ConfigOption = {
      id: "thought_level",
      name: "Thought",
      category: "thought_level",
      type: "select",
      currentValue: "low",
      options: [
        { value: "low", name: "Low" },
        { value: "high", name: "High" },
      ],
    };

    // Same Agent: inherit the Bot's model/thought and resolve labels from its catalog.
    expect(resolveMemberInheritedModelLabel("codex", "shared-model", "codex", oldModelOpt)).toBe("Shared Model");
    expect(resolveMemberInheritedThoughtLabel("codex", "low", "codex", oldThoughtOpt)).toBe("Low");

    // Space overrides the Agent: inherited value falls back to the new Agent default
    // instead of resolving the old Agent's configured model/thought.
    expect(resolveMemberInheritedModelLabel("codex", "old-model", "claude-code", oldModelOpt)).toBe("Agent 默认");
    expect(resolveMemberInheritedModelLabel("codex", "shared-model", "claude-code", oldModelOpt)).toBe("Agent 默认");
    expect(resolveMemberInheritedThoughtLabel("codex", "low", "claude-code", oldThoughtOpt)).toBe("Agent 默认");
  });

  it("preserves cached agent default currentValue when merging live session updates", () => {
    const probed: ConfigOption = {
      id: "model",
      name: "Model",
      category: "model",
      type: "select",
      currentValue: "claude-sonnet",
      options: [
        { value: "claude-sonnet", name: "Claude Sonnet" },
        { value: "claude-opus", name: "Claude Opus" },
      ],
    };
    const fromSingleChatSwitch: ConfigOption = {
      id: "model",
      name: "Model",
      category: "model",
      type: "select",
      currentValue: "claude-opus",
      options: [
        { value: "claude-sonnet", name: "Claude Sonnet" },
        { value: "claude-opus", name: "Claude Opus" },
        { value: "claude-haiku", name: "Claude Haiku" },
      ],
    };

    expect(findModelOption([probed])?.id).toBe("model");

    // Live session push (updateDefault = false) refreshes options list without overwriting Agent default.
    const mergedFromSession = mergeCachedConfigOption(probed, fromSingleChatSwitch, false);
    expect(mergedFromSession.currentValue).toBe("claude-sonnet");
    expect(flattenModels(mergedFromSession).map((m) => m.value)).toEqual([
      "claude-sonnet",
      "claude-opus",
      "claude-haiku",
    ]);

    // Authoritative probe/refresh (updateDefault = true) updates Agent default.
    const mergedFromProbe = mergeCachedConfigOption(probed, fromSingleChatSwitch, true);
    expect(mergedFromProbe.currentValue).toBe("claude-opus");

    // First-time capture with no existing cache seeds both options and default.
    const seeded = mergeCachedConfigOption(undefined, probed, false);
    expect(seeded.currentValue).toBe("claude-sonnet");
  });
});
