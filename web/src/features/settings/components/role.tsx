import type { ComponentProps } from "react";
import { Choice } from "@/components/choice";
import { roleWidth } from "./measures";

/** The role of a person or an agent, to change. */
export function RoleChoice(props: ComponentProps<typeof Choice> & { label: string }) {
  return <Choice {...props} className={roleWidth} />;
}

/** The same place for a role that cannot be changed here. */
export function FixedRole({ children }: { children: string }) {
  return <span className={`${roleWidth} border border-transparent px-2.5`}>{children}</span>;
}
