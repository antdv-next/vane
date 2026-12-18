/**
 * The host prepends context blocks to the user's prompt before it reaches an
 * agent: <bot-context> (Bot identity), <handoff-context> (switched agent),
 * <fork-context> (copied transcript of a forked chat) and <import-context>
 * (transcript brought in from an .xchat package). They nest in the order they
 * were injected, so a forked Bot chat arrives as
 *
 *   <fork-context>…</fork-context>
 *
 *   <bot-context>…</bot-context>
 *
 *   the user's actual message
 *
 * The transcript keeps that raw text, so the UI has to peel every wrapper off
 * before rendering the bubble; leaving one behind shows the injected block
 * (SOUL.md, MEMORY.md, …) as if the user had typed it.
 */
export type InjectedContextKind = "import" | "fork" | "handoff" | "bot";

export interface ParsedPrompt {
  /** Outermost injected block, used to label the context divider. */
  kind: InjectedContextKind | null;
  /** Bodies of every injected block, outermost first. */
  context: string;
  /** What the user actually typed. */
  task: string;
}

/** Same depth bound as the host's stripDisplayContext, so both sides agree. */
const MAX_INJECTED_DEPTH = 64;

export function parseInjectedPrompt(raw: string): ParsedPrompt {
  let rest = raw.trim();
  const parts: { kind: InjectedContextKind; text: string }[] = [];
  const unwrap = (tag: InjectedContextKind): boolean => {
    const open = `<${tag}-context>`;
    const close = `</${tag}-context>`;
    if (!rest.startsWith(open)) return false;
    const end = rest.indexOf(close);
    if (end === -1) return false;
    parts.push({ kind: tag, text: rest.slice(open.length, end).trim() });
    rest = rest.slice(end + close.length).trim();
    return true;
  };
  for (let i = 0; i < MAX_INJECTED_DEPTH; i++) {
    if (!unwrap("import") && !unwrap("fork") && !unwrap("handoff") && !unwrap("bot")) break;
  }
  const kind = parts[0]?.kind ?? null;
  return {
    kind,
    context: parts.map((part) => part.text).join("\n\n---\n\n"),
    task: kind ? rest : raw,
  };
}

/**
 * The user's own words, with every injected wrapper peeled off. Anywhere that
 * labels a turn (diff card headers, the message rail) must go through this, or
 * a forked chat leaks its whole <fork-context> into the label.
 */
export function stripInjectedContext(raw: string): string {
  return parseInjectedPrompt(raw).task;
}
