import type { ComponentProps, ReactNode } from "react";
import { innerRowClass } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

/**
 * One kind of thing that belongs to an issue, such as its files. While there is nothing of it, a
 * button in the line below the description stands for the whole section.
 */
export interface IssuePart {
  /** The button that adds the first one. Null when the section is there or nobody may add. */
  add: ReactNode;
  /** Null while there is nothing to show. */
  section: ReactNode;
}

/** Adds the first thing of its kind. */
export function AddButton(props: ComponentProps<typeof Button>) {
  return (
    <Button type="button" variant="ghost" size="sm" className="text-muted-foreground" {...props} />
  );
}

/** The line with the buttons for all that an issue does not have yet. */
export function AddLine({ children }: { children: ReactNode }) {
  return (
    <div className="pull-start flex flex-wrap gap-y-1 [--pull:11px] print:hidden">{children}</div>
  );
}

interface PartRowProps {
  icon: ReactNode;
  /** How it belongs to the issue. */
  kind: string;
  /** Follows the kind, such as the key of an issue. */
  detail?: ReactNode;
  /** The name, on the edge that all names share. */
  children: ReactNode;
  /** Stands at the right end. */
  end?: ReactNode;
  /** A sentence below the name. */
  note?: ReactNode;
}

/** A line of a section. With little room the kind moves below the name. */
export function PartRow({ icon, kind, detail, children, end, note }: PartRowProps) {
  const row = (
    <>
      <span className="flex size-4 shrink-0 items-center justify-center text-muted-foreground *:size-4">
        {icon}
      </span>
      <div className="flex min-w-0 flex-1 items-center gap-2 @max-lg:flex-col-reverse @max-lg:items-stretch @max-lg:gap-0">
        <div className="flex min-w-0 shrink-0 gap-2 text-muted-foreground text-xs">
          <span title={kind} className="w-32 truncate @max-lg:w-auto">
            {kind}
          </span>
          {detail}
        </div>
        <div className="flex min-w-0 flex-1">{children}</div>
      </div>
      {end}
    </>
  );
  const rowClass = cn(innerRowClass, "relative @max-lg:min-h-13");
  if (!note) return <li className={rowClass}>{row}</li>;
  return (
    <li>
      <div className={rowClass}>{row}</div>
      {/* Below the name, which stands after the icon and the kind. */}
      <p className="pb-2 pl-40 text-xs @max-lg:pl-6">{note}</p>
    </li>
  );
}
