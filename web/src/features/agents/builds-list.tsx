import { ArrowDown, ArrowUp } from "lucide-react";
import { useMemo, useState } from "react";
import type { AgentBuild } from "@/api/types";
import { IconButton } from "@/components/icon-button";
import { Button } from "@/components/ui/button";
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
  fold = false,
  onMoveWaiting,
  reorderPending = false,
  emptyText,
  now = Date.now(),
  className,
}: {
  builds: readonly AgentBuild[];
  showIssueKey?: boolean;
  /** When true and more than 3 builds exist, show running, waiting, and the last finished build. */
  fold?: boolean;
  /** Optional handler to move a waiting build up (-1) or down (+1). */
  onMoveWaiting?: (build: AgentBuild, dir: -1 | 1) => void;
  reorderPending?: boolean;
  emptyText?: string;
  now?: number;
  className?: string;
}) {
  const [expanded, setExpanded] = useState(false);
  const [movingBuild, setMovingBuild] = useState<{ id: string; dir: -1 | 1 } | null>(null);
  const ordered = useMemo(() => sortBuilds(builds), [builds]);

  if (ordered.length === 0) {
    return emptyText ? (
      <p className={cn("text-muted-foreground text-[13px]", className)}>{emptyText}</p>
    ) : null;
  }

  const waitingBuilds = ordered.filter((b) => b.state === "waiting");
  const canReorder = Boolean(onMoveWaiting && waitingBuilds.length > 1);
  const activeCount = ordered.filter((b) => b.state === "running" || b.state === "waiting").length;
  const shouldFold = fold && ordered.length > 3 && ordered.length > activeCount + 1;
  const visible = shouldFold && !expanded ? ordered.slice(0, activeCount + 1) : ordered;

  let waitingPos = 0;

  return (
    <div className={cn("grid", className)}>
      <ul className="divide-y border-t">
        {visible.map((build) => {
          const pos = build.state === "waiting" ? ++waitingPos : null;
          const waitIdx = pos !== null ? pos - 1 : -1;
          const isFirstWait = waitIdx === 0;
          const isLastWait = waitIdx === waitingBuilds.length - 1;
          return (
            <li
              key={build.id}
              onKeyDown={(event) => {
                if (!canReorder || !onMoveWaiting || build.state !== "waiting") return;
                if (event.altKey && event.key === "ArrowUp" && !isFirstWait) {
                  event.preventDefault();
                  onMoveWaiting(build, -1);
                } else if (event.altKey && event.key === "ArrowDown" && !isLastWait) {
                  event.preventDefault();
                  onMoveWaiting(build, 1);
                }
              }}
              className="flex min-h-11 items-center gap-3 py-2 text-[13px] max-sm:flex-col max-sm:items-stretch max-sm:gap-1"
            >
              <div className="flex min-w-0 flex-1 items-center gap-2.5">
                <StatusDot tone={buildDotTone(build.state)} />
                {pos !== null && (
                  <span className="w-6 shrink-0 text-muted-foreground tabular-nums">
                    {t("agents.runners.buildQueuePos", { pos })}
                  </span>
                )}
                <code className="min-w-0 flex-1 truncate font-mono text-[12.5px] max-sm:whitespace-normal max-sm:break-words">
                  {build.command}
                </code>
              </div>
              <div className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 max-sm:pl-[17px]">
                {showIssueKey && build.issue_key && (
                  <span className="shrink-0 text-muted-foreground tabular-nums">
                    {build.issue_key}
                  </span>
                )}
                <span
                  className={cn(
                    "shrink-0 sm:min-w-20",
                    build.state === "failed" || build.state === "time"
                      ? "text-[var(--tag-red)]"
                      : build.state === "running"
                        ? "text-foreground"
                        : "text-muted-foreground",
                  )}
                >
                  {t(`agents.runners.buildState.${build.state}`)}
                  {/* "Done" already says exit 0. */}
                  {build.exit_code ? (
                    <span className="ml-1.5 font-mono text-xs tabular-nums">
                      {t("agents.runners.buildExit", { code: build.exit_code })}
                    </span>
                  ) : null}
                </span>
                <span className="shrink-0 text-muted-foreground tabular-nums sm:min-w-32 sm:text-right">
                  {buildTimeText(build, now)}
                </span>
                {canReorder && onMoveWaiting && build.state === "waiting" && (
                  <span className="flex shrink-0 items-center gap-0.5">
                    <IconButton
                      label={t("agents.runners.buildMoveUp")}
                      pending={
                        reorderPending && movingBuild?.id === build.id && movingBuild.dir === -1
                      }
                      disabled={isFirstWait || reorderPending}
                      className="size-6"
                      onClick={() => {
                        setMovingBuild({ id: build.id, dir: -1 });
                        onMoveWaiting(build, -1);
                      }}
                      onKeyDown={(event) => {
                        if (event.key === "ArrowUp" && !isFirstWait) {
                          event.preventDefault();
                          setMovingBuild({ id: build.id, dir: -1 });
                          onMoveWaiting(build, -1);
                        }
                      }}
                    >
                      <ArrowUp aria-hidden="true" className="size-3.5" />
                    </IconButton>
                    <IconButton
                      label={t("agents.runners.buildMoveDown")}
                      pending={
                        reorderPending && movingBuild?.id === build.id && movingBuild.dir === 1
                      }
                      disabled={isLastWait || reorderPending}
                      className="size-6"
                      onClick={() => {
                        setMovingBuild({ id: build.id, dir: 1 });
                        onMoveWaiting(build, 1);
                      }}
                      onKeyDown={(event) => {
                        if (event.key === "ArrowDown" && !isLastWait) {
                          event.preventDefault();
                          setMovingBuild({ id: build.id, dir: 1 });
                          onMoveWaiting(build, 1);
                        }
                      }}
                    >
                      <ArrowDown aria-hidden="true" className="size-3.5" />
                    </IconButton>
                  </span>
                )}
              </div>
            </li>
          );
        })}
      </ul>
      {shouldFold && (
        <div className="border-t pt-1.5">
          <Button
            type="button"
            variant="ghost"
            size="xs"
            className="px-0 text-muted-foreground hover:bg-transparent hover:text-foreground"
            onClick={() => setExpanded((prev) => !prev)}
          >
            {expanded
              ? t("agents.runners.buildsShowLess")
              : t("agents.runners.buildsShowAll", { count: ordered.length })}
          </Button>
        </div>
      )}
    </div>
  );
}
