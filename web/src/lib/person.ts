import { initials } from "./text";

export interface NamedPerson {
  kind?: string | null;
  agent_type?: string | null;
  owner_id?: string | null;
  name: string;
  owner_name?: string | null;
}

/** True for an agent that works on a runner. */
export function isRunnerAgent(person: Pick<NamedPerson, "kind" | "agent_type">): boolean {
  return person.kind === "agent" && person.agent_type === "runner";
}

/** True for a connected program (or an agent row without runner type). */
export function isProgramAgent(person: Pick<NamedPerson, "kind" | "agent_type">): boolean {
  return person.kind === "agent" && person.agent_type !== "runner";
}

export interface GroupedUsers<T> {
  people: T[];
  agents: T[];
  programs: T[];
}

/** Splits users into People, Agents (runner), and Connected programs, with own agents first. */
export function groupUsers<T extends NamedPerson>(
  users: readonly T[],
  ownUserId?: string,
): GroupedUsers<T> {
  const people: T[] = [];
  const agents: T[] = [];
  const programs: T[] = [];
  for (const user of users) {
    if (isRunnerAgent(user)) agents.push(user);
    else if (isProgramAgent(user)) programs.push(user);
    else people.push(user);
  }
  const ownFirst = (a: T, b: T) => {
    if (ownUserId) {
      const aOwn = a.owner_id === ownUserId;
      const bOwn = b.owner_id === ownUserId;
      if (aOwn !== bOwn) return aOwn ? -1 : 1;
    }
    return a.name.localeCompare(b.name);
  };
  agents.sort(ownFirst);
  programs.sort(ownFirst);
  return { people, agents, programs };
}

/** Returns the owner suffix for an agent, or undefined when none should be shown. */
export function personOwner(person: NamedPerson): string | undefined {
  return person.kind === "agent" && person.owner_name ? person.owner_name : undefined;
}

/** Formats "Name · Owner" for an agent with an owner, and the bare name otherwise. */
export function personName(person: NamedPerson): string {
  const owner = personOwner(person);
  return owner ? `${person.name} · ${owner}` : person.name;
}

export interface OwnerMark {
  /** The first name, or the whole one when that alone would not tell two agents apart. */
  short: string;
  /** Another person has an agent that looks the same where only its picture shows. */
  twin: boolean;
  /** Another person has a lookalike agent whose single-letter avatar badge is the same. */
  sameBadge: boolean;
}

/** The owners of agents for places with little room, by the ID of the agent. */
export function ownerMarks(
  people: readonly (NamedPerson & { id: string; program?: string | null })[],
  locale?: string,
): Map<string, OwnerMark> {
  const agents = people.flatMap((person) => {
    const owner = personOwner(person);
    if (!owner) return [];
    const look = person.program || person.name.toLowerCase();
    const badge = [...initials(owner, locale)].slice(0, 1).join("");
    return [{ id: person.id, look, badge, owner, first: owner.trim().split(/\s+/)[0] ?? owner }];
  });
  const alike = new Map<string, Set<string>>();
  const collidingBadge = new Map<string, Set<string>>();
  const sameFirst = new Map<string, Set<string>>();
  const note = (into: Map<string, Set<string>>, key: string, owner: string) =>
    into.set(key, (into.get(key) ?? new Set()).add(owner));
  for (const { look, badge, owner, first } of agents) {
    note(alike, look, owner);
    note(collidingBadge, `${look}\0${badge}`, owner);
    note(sameFirst, first, owner);
  }
  return new Map(
    agents.map(({ id, look, badge, owner, first }) => [
      id,
      {
        short: (sameFirst.get(first)?.size ?? 0) > 1 ? owner : first,
        twin: (alike.get(look)?.size ?? 0) > 1,
        sameBadge: (collidingBadge.get(`${look}\0${badge}`)?.size ?? 0) > 1,
      },
    ]),
  );
}
