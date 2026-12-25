import { type NamedPerson, personName, personOwner } from "@/lib/person";
import { cn } from "@/lib/utils";

interface PersonNameProps {
  user: NamedPerson;
  /** Stands for the name of the owner where there is little room. The tooltip has all of it. */
  owner?: string;
  className?: string;
}

/**
 * Renders a person or agent name. For an agent with an owner, shows " · Owner" in a quieter tone.
 * Both parts shrink without wrapping so the owner stays readable in narrow rows.
 */
export function PersonName({ user, owner: short, className }: PersonNameProps) {
  const whole = personOwner(user);
  const owner = whole && (short ?? whole);
  if (!owner) {
    return (
      <span className={cn("min-w-0 truncate", className)} title={user.name}>
        {user.name}
      </span>
    );
  }
  const full = personName(user);
  return (
    <span className={cn("inline-flex min-w-0 max-w-full items-baseline", className)} title={full}>
      <span className="min-w-0 shrink-[2] truncate">{user.name}</span>
      <span className="shrink-0 whitespace-pre font-normal text-muted-foreground">{" · "}</span>
      <span className="min-w-0 max-w-[50%] shrink truncate font-normal text-muted-foreground">
        {owner}
      </span>
    </span>
  );
}
