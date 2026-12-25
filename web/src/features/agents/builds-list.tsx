import { useMemo } from "react";
import type { AgentBuild } from "@/api/types";
import { t } from "@/i18n";
import { formatClockTime } from "@/lib/format";
import { cn } from "@/lib/utils";
import { formatStepDuration } from "./logic";
import { StatusDot } from "./status";

function buildOrderWeight(state: AgentBuild["state"]): number {
  if (state === "running") return 0;
  if (state === "waiting") return 1;
  return 2;
}

/** Sorts running first, then waiting by sort_order/age, then newest finished. */
export function sortBuilds(builds: readonly AgentBuild[]): AgentBuild[] {
  return builds.slice().sort((a, b) => {
    const wa = buildOrderWeight(a.state);
    const wb = buildOrderWeight(b.state);
    if (wa !== wb) return wa - wb;
    if (wa === 1)
      return a.sort_order - b.sort_order || a.queued_at - b.queued_at || a.id.localeCompare(b.id);
    if (wa === 0)
      return (
        (a.started_at ?? a.queued_at) - (b.started_at ?? b.queued_at) || a.id.localeCompare(b.id)
      );
    return (b.ended_at ?? b.queued_at) - (a.ended_at ?? a.queued_at) || b.id.localeCompare(a.id);
  });
}

function buildDotTone(state: AgentBuild["state"]): "running" | "waiting" | "error" | "idle" {
  if (state === "running") return "running";
  if (state === "waiting") return "waiting";
  if (state === "failed" || state === "time") return "error";
  return "idle";
}

function buildTimeText(build: AgentBuild, now: number): string {
  if (build.started_at && build.ended_at) {
    return `${formatClockTime(build.started_at, now)} · ${formatStepDuration(build.ended_at - build.started_at)}`;
  }
  if (build.started_at) {
    return `${formatClockTime(build.started_at, now)} · ${formatStepDuration(Math.max(1000, now - build.started_at))}`;
  }
  return formatClockTime(build.queued_at, now);
}

/** Compact divided list of waiting, running, and recent builds (no build output). */
export function BuildsList({
  builds,
  showIssueKey = true,
  emptyText,
  now = Date.now(),
  className,
}: {
  builds: readonly AgentBuild[];
  showIssueKey?: boolean;
  emptyText?: string;
  now?: number;
  className?: string;
}) {
  const ordered = useMemo(() => sortBuilds(builds), [builds]);
  if (ordered.length === 0) {
    return emptyText ? (
      <p className={cn("text-muted-foreground text-[13px]", className)}>{emptyText}</p>
    ) : null;
  }

  let waitingPos = 0;

  return (
    <ul className={cn("divide-y border-t", className)}>
      {ordered.map((build) => {
        const pos = build.state === "waiting" ? ++waitingPos : null;
        return (
          <li
            key={build.id}
            className="flex min-h-11 items-center gap-3 py-2 text-[13px] max-sm:flex-wrap max-sm:gap-y-1"
          >
            <StatusDot tone={buildDotTone(build.state)} />
            {pos !== null && (
              <span className="w-6 shrink-0 text-muted-foreground tabular-nums">
                {t("agents.runners.buildQueuePos", { pos })}
              </span>
            )}
            <code className="min-w-0 flex-1 truncate font-mono text-[12.5px]">{build.command}</code>
            {showIssueKey && build.issue_key && (
              <span className="shrink-0 text-muted-foreground tabular-nums">{build.issue_key}</span>
            )}
            <span
              className={cn(
                "shrink-0",
                build.state === "failed" || build.state === "time"
                  ? "text-[var(--tag-red)]"
                  : build.state === "running"
                    ? "text-foreground"
                    : "text-muted-foreground",
              )}
            >
              {t(`agents.runners.buildState.${build.state}`)}
            </span>
            <span className="shrink-0 text-muted-foreground tabular-nums">
              {buildTimeText(build, now)}
            </span>
            {build.exit_code !== null && (
              <span
                className={cn(
                  "shrink-0 font-mono text-xs tabular-nums",
                  build.exit_code === 0 ? "text-muted-foreground" : "text-[var(--tag-red)]",
                )}
              >
                {t("agents.runners.buildExit", { code: build.exit_code })}
              </span>
            )}
          </li>
        );
      })}
    </ul>
  );
}
