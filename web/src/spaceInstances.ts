import { spaceActorId, type SpaceActorRef } from "./transcript";

// How a space shows members that run several instances. A member is numbered
// ("前端 #1" / "前端 #2") only once it has a parallel instance.

/** Bot ids that have, or had in this session, a parallel instance. */
export function numberedSpaceBots(...lists: Iterable<SpaceActorRef>[]): Set<string> {
  const out = new Set<string>();
  for (const list of lists) for (const ref of list) if (ref.workerId && ref.botId) out.add(ref.botId);
  return out;
}

/** Slot of an instance: 1 for the main one, n for "<botId>~<n>". */
export function spaceInstanceSlot(ref: SpaceActorRef): number {
  const n = Number(/~(\d+)$/.exec(ref.workerId ?? "")?.[1]);
  return n > 1 ? n : 1;
}

/** Name to display; unlike spaceActorName it numbers the main instance too when needed. */
export function spaceActorLabel(ref: SpaceActorRef, numbered: ReadonlySet<string>): string {
  if (ref.workerId) return ref.instanceName || `${ref.botName ?? ""} #${spaceInstanceSlot(ref)}`.trim();
  const name = ref.botName || "";
  return name && numbered.has(ref.botId ?? "") ? `${name} #1` : name;
}

export interface SpaceInstanceGroup<T> {
  botId: string;
  main: T;
  /** Every instance ordered by slot, `main` included. */
  instances: T[];
}

/** Groups live rows by member, keeping the order in which members first appear. */
export function groupSpaceInstances<T extends SpaceActorRef>(rows: readonly T[]): SpaceInstanceGroup<T>[] {
  const byBot = new Map<string, T[]>();
  for (const row of rows) {
    const list = byBot.get(row.botId ?? "");
    if (list) list.push(row);
    else byBot.set(row.botId ?? "", [row]);
  }
  return [...byBot].map(([botId, list]) => {
    const instances = [...list].sort((a, b) => spaceInstanceSlot(a) - spaceInstanceSlot(b));
    return { botId, main: instances[0], instances };
  });
}

/** Distinct instances of one member across live rows and past runs, ordered by slot. */
export function spaceInstancesOf(botId: string, ...lists: Iterable<SpaceActorRef>[]): SpaceActorRef[] {
  const seen = new Map<string, SpaceActorRef>();
  for (const list of lists) {
    for (const ref of list) {
      const id = spaceActorId(ref);
      if (ref.botId === botId && !seen.has(id)) seen.set(id, ref);
    }
  }
  return [...seen.values()].sort((a, b) => spaceInstanceSlot(a) - spaceInstanceSlot(b));
}

// The execution details dialog is opened with an instance id, or with this id
// to show every instance of a member together.
const ALL_INSTANCES = "~*";

export function allSpaceInstancesId(botId: string): string {
  return botId + ALL_INSTANCES;
}

/** The member behind an "all instances" id, or null for the id of one instance. */
export function allSpaceInstancesBot(id: string): string | null {
  return id.endsWith(ALL_INSTANCES) ? id.slice(0, -ALL_INSTANCES.length) : null;
}
