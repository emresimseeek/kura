import { Link } from "@tanstack/react-router";
import { Bot, CalendarDays, CircleSlash2, ListTree } from "lucide-react";
import type { ComponentProps, ReactNode } from "react";
import type { AgentState, Issue } from "@/api/types";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { Lookup } from "./lookup";

function Mark({ className, ...props }: ComponentProps<"span">) {
  return (
    <span
      className={cn(
        "inline-flex h-5 shrink-0 items-center gap-1 text-muted-foreground text-xs tabular-nums [&_svg]:size-3.5",
        className,
      )}
      {...props}
    />
  );
}

/** Overdue dates say so in words for screen readers and on hover. */
export function DueMark({ issue, lookup }: { issue: Issue; lookup: Lookup }) {
  if (!issue.due_date) return null;
  const overdue = lookup.isOverdue(issue);
  return (
    <Mark
      className={cn(overdue && "font-medium text-destructive")}
      title={overdue ? t("issues.mark.overdue") : t("issues.field.due")}
    >
      <CalendarDays aria-hidden="true" />
      {formatDay(issue.due_date)}
      {overdue && <span className="sr-only">{t("issues.mark.overdue")}</span>}
    </Mark>
  );
}

export function ChildProgress({ issue }: { issue: Issue }) {
  if (issue.child_count === 0) return null;
  const label = t("issues.mark.children", {
    done: issue.child_done_count,
    total: issue.child_count,
  });
  return (
    <Mark title={label}>
      <ListTree aria-hidden="true" />
      <span aria-hidden="true">
        {issue.child_done_count}/{issue.child_count}
      </span>
      <span className="sr-only">{label}</span>
    </Mark>
  );
}

export function BlockedMark({ issue }: { issue: Issue }) {
  if (!issue.blocked || issue.resolved_at !== null) return null;
  return (
    <Mark className="font-medium text-destructive">
      <CircleSlash2 aria-hidden="true" />
      {t("issues.mark.blocked")}
    </Mark>
  );
}

export function AgentMark({ state }: { state: AgentState | null }) {
  if (!state) return null;
  const waiting = state === "needs_approval" || state === "not_started";
  return (
    <Mark className={cn(waiting && "font-medium text-foreground")}>
      <Bot aria-hidden="true" />
      {t(`issues.agent.${state}`)}
    </Mark>
  );
}

/** A link that opens an issue beside the current screen. */
export function PanelLink({
  issueKey,
  ...props
}: { issueKey: string } & Omit<ComponentProps<"a">, "href">) {
  return (
    <Link
      to="."
      search={(previous) => ({ ...previous, issue: issueKey })}
      draggable={false}
      {...props}
    />
  );
}

/** Buttons on a card or row. Neither they nor their menus start a drag or open the issue. */
export function Controls({ className, children }: { className?: string; children: ReactNode }) {
  return (
    <div data-controls="" className={cn("relative z-10 flex shrink-0 items-center", className)}>
      {children}
    </div>
  );
}
