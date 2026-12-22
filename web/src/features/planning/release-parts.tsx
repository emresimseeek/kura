import type { ReactNode } from "react";
import { Actions, innerRowClass } from "@/components/layout";
import { formatNumber } from "@/lib/format";
import { cn } from "@/lib/utils";

/* The frame of the screens of releases. What of it is known also stands while they load. */

/** The list and a planned version, so that nothing moves on the way from one to the other. */
export const releaseColumn = "max-w-[calc(72ch+20rem+2*var(--gutter))]";
/** A version that is out is a text to read. */
export const readingColumn = "max-w-[calc(72ch+2*var(--gutter))]";
/** The parts of one version. Other versions keep the larger distance of the column. */
export const releaseBody = "grid grid-cols-1 gap-4";
/** The one main button. Alone in its line it is as wide as there is room, and high enough to touch. */
export const mainAction = "@max-xl:order-first @max-xl:flex-1";

/** Around buttons that are lower than a finger needs: they take touches above and below them too. */
export const touchable =
  "pointer-coarse:[&>button]:relative pointer-coarse:[&>button]:after:absolute pointer-coarse:[&>button]:after:-inset-x-0.5 pointer-coarse:[&>button]:after:-inset-y-2.25";

/**
 * A fact that leads somewhere, among facts that do not. It is 24 px high and takes touches as far as
 * a button does, without moving the line that it stands in.
 */
export const factLinkClass =
  "relative -my-0.5 py-0.5 pointer-coarse:after:absolute pointer-coarse:after:inset-x-0 pointer-coarse:after:-inset-y-2.5 rounded-sm text-muted-foreground underline decoration-border underline-offset-4 outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring";

/** An issue in a release. */
export const issueRowClass = `${innerRowClass} group/row relative pointer-coarse:min-h-11`;
/** A version as a line, and one that says in a second one what it brought. */
export const versionRowClass = `${innerRowClass} relative gap-4 pointer-coarse:min-h-11`;
export const releasedRowClass = `${innerRowClass} relative min-h-13 gap-4`;
export const issueCountClass = "w-24 shrink-0 text-right @max-xl:hidden";
export const versionDayClass = "w-28 shrink-0 text-right @max-xl:w-auto";

/** The top of a version: its name, one line of facts, and what can be done, always at one place. */
export function Head({
  name,
  facts,
  actions,
  stacked = false,
}: {
  name: ReactNode;
  facts: ReactNode;
  actions?: ReactNode;
  /** Where there is little room the actions have a line of their own. */
  stacked?: boolean;
}) {
  return (
    <div
      // Takes the focus when what had it is gone, such as the button that made this version.
      data-release-head=""
      tabIndex={-1}
      className={cn(
        "flex items-start gap-x-6 gap-y-3 outline-none focus-visible:ring-0",
        stacked && "@max-xl:flex-col @max-xl:items-stretch",
      )}
    >
      <div className="grid min-w-0 flex-1 grid-cols-1 gap-1">
        <div className="flex min-h-9 min-w-0 items-center">{name}</div>
        <div className={cn("flex min-h-8 flex-wrap items-center gap-x-6 tabular-nums", touchable)}>
          {facts}
        </div>
      </div>
      {actions && (
        <Actions className={cn("h-9", touchable, stacked && "gap-2 @max-xl:ml-0")}>
          {actions}
        </Actions>
      )}
    </div>
  );
}

/** The heading of each part of a release: a line below it, and its buttons at the end. */
export function BlockHead({
  title,
  count,
  actions,
}: {
  title: ReactNode;
  count?: number;
  actions?: ReactNode;
}) {
  return (
    <div className="flex min-h-9 items-center gap-2 border-b">
      <h2 className="flex min-w-0 font-medium">{title}</h2>
      {count !== undefined && (
        <span className="text-muted-foreground tabular-nums">{formatNumber(count)}</span>
      )}
      {actions && <Actions className={cn("text-muted-foreground", touchable)}>{actions}</Actions>}
    </div>
  );
}
