import type { ComponentProps } from "react";
import { Choice } from "@/components/choice";

/** As wide in every row, so that the roles of a list stand below each other. */
const width = "w-28 shrink-0";

/** The role of a person or an agent, to change. */
export function RoleChoice(props: ComponentProps<typeof Choice> & { label: string }) {
  return <Choice {...props} className={width} />;
}

/** The same place for a role that cannot be changed here. */
export function FixedRole({ children }: { children: string }) {
  return <span className={`${width} border border-transparent px-2.5`}>{children}</span>;
}
