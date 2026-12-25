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
