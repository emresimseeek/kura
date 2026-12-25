export interface NamedPerson {
  kind?: string | null;
  name: string;
  owner_name?: string | null;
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
}

/** The owners of agents for places with little room, by the ID of the agent. */
export function ownerMarks(
  people: readonly (NamedPerson & { id: string; program?: string | null })[],
): Map<string, OwnerMark> {
  const agents = people.flatMap((person) => {
    const owner = personOwner(person);
    if (!owner) return [];
    const look = person.program || person.name.toLowerCase();
    return [{ id: person.id, look, owner, first: owner.trim().split(/\s+/)[0] ?? owner }];
  });
  const alike = new Map<string, Set<string>>();
  const sameFirst = new Map<string, Set<string>>();
  const note = (into: Map<string, Set<string>>, key: string, owner: string) =>
    into.set(key, (into.get(key) ?? new Set()).add(owner));
  for (const { look, owner, first } of agents) {
    note(alike, look, owner);
    note(sameFirst, first, owner);
  }
  return new Map(
    agents.map(({ id, look, owner, first }) => [
      id,
      {
        short: (sameFirst.get(first)?.size ?? 0) > 1 ? owner : first,
        twin: (alike.get(look)?.size ?? 0) > 1,
      },
    ]),
  );
}
