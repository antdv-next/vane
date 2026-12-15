import type { ConfigOption, ConfigSelectOption } from "./types";

export type FlatModel = { value: string; label: string; description?: string | null };

/**
 * CodeBuddy lists regional variants under the same display name (e.g.
 * "Deepseek-V4.1-Flash" for both deepseek-v4.1-flash and
 * deepseek-v4.1-flash-sg). Append the part of the id that tells them apart so
 * every distinct model id gets a unique, pickable label — even when a naive
 * suffix would collide with another model's existing label.
 */
export function disambiguateLabels(list: FlatModel[]): FlatModel[] {
  const counts = new Map<string, number>();
  for (const m of list) counts.set(m.label, (counts.get(m.label) ?? 0) + 1);

  const peersByLabel = new Map<string, FlatModel[]>();
  for (const m of list) {
    if ((counts.get(m.label) ?? 0) >= 2) {
      let peers = peersByLabel.get(m.label);
      if (!peers) {
        peers = [];
        peersByLabel.set(m.label, peers);
      }
      peers.push(m);
    }
  }

  const sharedByLabel = new Map<string, string>();
  for (const [label, peers] of peersByLabel) {
    let shared = peers[0].value;
    for (let k = 1; k < peers.length; k++) {
      const val = peers[k].value;
      let i = 0;
      while (i < shared.length && i < val.length && shared[i] === val[i]) i++;
      shared = shared.slice(0, i);
    }
    sharedByLabel.set(label, shared);
  }

  // First pass: propose tail-disambiguated labels for duplicate groups.
  const proposed = list.map((m) => {
    if ((counts.get(m.label) ?? 0) < 2) return m;
    const shared = sharedByLabel.get(m.label) ?? "";
    const tail = m.value.slice(shared.length);
    if (!tail) return m;
    return { ...m, label: `${m.label}${/^[-_.]/.test(tail) ? tail : ` (${tail})`}` };
  });

  // Second pass: resolve any secondary collision across the whole list
  // (e.g., disambiguating "M" + "-pro" colliding with another row already named "M-pro").
  const finalCounts = new Map<string, number>();
  for (const m of proposed) finalCounts.set(m.label, (finalCounts.get(m.label) ?? 0) + 1);

  const used = new Set<string>();
  return proposed.map((m, idx) => {
    if ((finalCounts.get(m.label) ?? 0) < 2) {
      used.add(m.label);
      return m;
    }
    const orig = list[idx];
    let candidate = `${orig.label} (${orig.value})`;
    if (used.has(candidate)) {
      let n = 2;
      while (used.has(`${candidate} #${n}`)) n++;
      candidate = `${candidate} #${n}`;
    }
    used.add(candidate);
    return { ...m, label: candidate };
  });
}

export function flattenModels(o: ConfigOption | null | undefined): FlatModel[] {
  if (!o?.options) return [];
  const list = o.options;
  const flat: FlatModel[] =
    Array.isArray(list) && list.length && "group" in (list[0] as object)
      ? (list as { group: string; name: string; options: ConfigSelectOption[] }[]).flatMap((g) =>
          g.options.map((x) => ({ value: x.value, label: `${x.name} · ${g.name}`, description: x.description })),
        )
      : (list as ConfigSelectOption[]).map((x) => ({ value: x.value, label: x.name, description: x.description }));
  return disambiguateLabels(flat);
}

/**
 * Agents like CodeBuddy put the billing multiplier in the option description.
 * CN returns "x0.29 credits", the international gateway returns a bare "x0.29";
 * some other agents use the "0.29x" form.
 */
export function creditOf(description?: string | null): string | null {
  if (!description) return null;
  const prefixed = /(?:^|\s)[x×]\s*(\d+(?:\.\d+)?)(?=\s|$)/i.exec(description);
  if (prefixed) return `x${prefixed[1]}`;
  const suffixed = /(?:^|\s)(\d+(?:\.\d+)?)\s*[x×](?=\s|$)/i.exec(description);
  return suffixed ? `x${suffixed[1]}` : null;
}

export function isFreeCredit(credit: string): boolean {
  return Number(credit.slice(1)) === 0;
}

/**
 * Resolves a model value (or fallback label) to the exact same display name
 * Chat's ProviderPicker renders (including group suffix and disambiguation).
 */
export function resolveModelLabel(opt: ConfigOption | null | undefined, raw: string | null | undefined): string {
  const target = (raw ?? "").trim();
  if (!target) return "";
  const models = flattenModels(opt);
  if (!models.length) return target;
  const byValue = models.find((m) => m.value === target);
  if (byValue) return byValue.label;
  const byLabel = models.find((m) => m.label === target);
  if (byLabel) return byLabel.label;
  return target;
}

export type EffortKey = "low" | "medium" | "high" | "xhigh" | "max";

export const DEFAULT_EFFORTS: { value: EffortKey; label: string }[] = [
  { value: "low", label: "Low" },
  { value: "medium", label: "Medium" },
  { value: "high", label: "High" },
  { value: "xhigh", label: "Extra High" },
  { value: "max", label: "Max" },
];

export function findModelOption(configOptions: ConfigOption[] | null | undefined): ConfigOption | null {
  if (!configOptions?.length) return null;
  return (
    configOptions.find((o) => o.category === "model") ??
    configOptions.find((o) => o.type === "select" && o.id.toLowerCase().includes("model")) ??
    null
  );
}

/**
 * Merges a newly observed ACP ConfigOption into the per-agent cache.
 * Only authoritative probes/refreshes (updateDefault = true) overwrite the
 * cached Agent default `currentValue`; live session updates only refresh the
 * option catalog so switching a model or thought level inside a single Chat or
 * Bot conversation never leaks into New Chat, Bots, or Space displays.
 */
export function mergeCachedConfigOption(
  existing: ConfigOption | undefined,
  incoming: ConfigOption,
  updateDefault: boolean,
): ConfigOption {
  if (!existing || updateDefault) {
    return { ...incoming };
  }
  return {
    ...incoming,
    currentValue: existing.currentValue ?? incoming.currentValue,
  };
}

export function findThoughtOption(configOptions: ConfigOption[] | null | undefined): ConfigOption | null {
  if (!configOptions?.length) return null;
  const byCat = configOptions.find((o) => o.category === "thought_level");
  if (byCat) return byCat;
  return (
    configOptions.find((o) => {
      if (o.type !== "select") return false;
      const id = o.id.toLowerCase();
      return id.includes("thought") || id.includes("reason") || id.includes("effort");
    }) ?? null
  );
}

/**
 * Picks the thought-level option the composer should offer. A live session's
 * own option list is authoritative: when it reports options but no thought
 * level, the current model has no reasoning-effort knob (Command Code's free
 * models, for one), so cached levels captured for another model must not be
 * offered. Cached levels only stand in while the session has not loaded its
 * options yet.
 */
export function resolveThoughtOption(
  liveOptions: ConfigOption[] | null | undefined,
  cached: ConfigOption | null | undefined,
  inSession: boolean,
): ConfigOption | null {
  const live = findThoughtOption(liveOptions);
  if (live) return live;
  if (inSession && liveOptions?.length) return null;
  return cached ?? null;
}

export function flattenThoughtOptions(o: ConfigOption | null | undefined): { value: string; label: string }[] {
  if (!o?.options?.length) return DEFAULT_EFFORTS;
  const list = o.options;
  const flat =
    Array.isArray(list) && list.length && "group" in (list[0] as object)
      ? (list as { group: string; name: string; options: ConfigSelectOption[] }[]).flatMap((g) =>
          g.options.map((x) => ({ value: x.value, label: x.name || x.value })),
        )
      : (list as ConfigSelectOption[]).map((x) => ({ value: x.value, label: x.name || x.value }));
  return flat.length ? flat : DEFAULT_EFFORTS;
}

export function effortTierOf(val: string): EffortKey {
  const s = (val || "").toLowerCase();
  if (s.includes("max")) return "max";
  if (s.includes("xhigh") || s.includes("extra")) return "xhigh";
  if (s.includes("high")) return "high";
  if (s.includes("med")) return "medium";
  return "low";
}

export function resolveThoughtLabel(opt: ConfigOption | null | undefined, raw: string | null | undefined): string {
  const target = (raw ?? "").trim();
  if (!target) return "";
  const list = flattenThoughtOptions(opt);
  const hit = list.find((e) => e.value === target) ?? DEFAULT_EFFORTS.find((e) => e.value === target);
  return hit?.label ?? target;
}

/**
 * A Bot's model/thought settings belong to its globally bound Agent. When a
 * space overrides the member's Agent, inherited model/thought must fall back
 * to the new Agent's defaults instead of reusing the old Agent's configured
 * value (which may not exist on the new provider).
 */
export function resolveMemberInheritedModelLabel(
  botAgentId: string,
  botModelValue: string | undefined,
  effectiveAgentId: string,
  cachedModelOption: ConfigOption | null | undefined,
): string {
  if (!botModelValue || !effectiveAgentId || effectiveAgentId !== botAgentId) return "Agent 默认";
  return resolveModelLabel(cachedModelOption, botModelValue);
}

export function resolveMemberInheritedThoughtLabel(
  botAgentId: string,
  botThoughtValue: string | undefined,
  effectiveAgentId: string,
  cachedThoughtOption: ConfigOption | null | undefined,
): string {
  if (!botThoughtValue || !effectiveAgentId || effectiveAgentId !== botAgentId) return "Agent 默认";
  return resolveThoughtLabel(cachedThoughtOption, botThoughtValue);
}
