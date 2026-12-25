import { ChevronDown, ChevronUp, FileText, X } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { useJobSteps } from "@/api/runners";
import type { AgentJob, JobStep, TalkWaiter } from "@/api/types";
import { Markdown } from "@/components/editor";
import { Button } from "@/components/ui/button";
import { formatElapsed } from "@/features/issues/duration";
import { t as defaultT } from "@/i18n";
import { listText } from "@/lib/format";
import { cn } from "@/lib/utils";
import { formatStepDuration, parseDiffStat } from "./logic";
import { formatToolCall, formatToolCallActive, pairSteps, toolKind } from "./run-steps";
import { jobStateTone, jobWaitText, StatusDot } from "./status";
import { toolIcons } from "./tool-icons";

type TranslateFn = typeof defaultT;

function useSecond(active: boolean): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!active) return;
    setNow(Date.now());
    const id = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [active]);
  return now;
}

export function isTalkJobOpen(job: AgentJob | null | undefined): job is AgentJob {
  return Boolean(
    job && (job.state === "running" || job.state === "queued" || job.state === "waiting"),
  );
}

/** Formats elapsed seconds compactly ("12 s", "1m 4s" via shared duration formatting). */
export function formatLiveElapsed(startedAt: number, now: number): string {
  const seconds = Math.max(0, Math.floor((now - startedAt) / 1000));
  if (seconds < 60) return `${seconds} s`;
  return formatElapsed(seconds);
}

/** Builds the single calm live line from sending/job state, clock, and newest step. */
export function liveLineText({
  job,
  steps,
  sending,
  now,
  translate = defaultT,
}: {
  job: AgentJob | null;
  steps: readonly JobStep[];
  sending: boolean;
  now: number;
  translate?: TranslateFn;
}): string {
  if (sending && !isTalkJobOpen(job)) {
    return translate("agents.live.sending");
  }
  if (!job || !isTalkJobOpen(job)) return "";

  if (job.runner_away && (job.state === "running" || job.state === "queued")) {
    return translate("agents.state.runnerAway");
  }
  const waitText = jobWaitText(job);
  if (job.state === "waiting") {
    return waitText || translate("agents.state.waiting");
  }
  if (job.state === "queued") {
    return waitText || translate("agents.live.waitingForPlace");
  }

  const startedAt = job.started_at ?? job.created_at;
  const base = translate("agents.live.workingFor", { time: formatLiveElapsed(startedAt, now) });
  const action = currentLiveAction(steps, translate);
  return action ? `${base} · ${action}` : base;
}

function currentLiveAction(steps: readonly JobStep[], translate: TranslateFn): string {
  for (let i = steps.length - 1; i >= 0; i--) {
    const step = steps[i];
    if (!step) continue;
    if (step.kind === "tool") {
      return formatToolCallActive(step.title, step.body, translate);
    }
    if (step.kind === "status" && step.title) {
      return step.title;
    }
    if (step.kind === "error" && step.title) {
      return step.title;
    }
  }
  return "";
}

/**
 * Extracts partial answer text written after the last tool step while a talk job runs.
 * Returns "" when no text has been streamed after the last tool call yet.
 */
export function liveAnswerText(steps: readonly JobStep[]): string {
  let after = "";
  let prevWasText = false;
  let prevAt = 0;
  for (const step of steps) {
    if (step.kind === "tool") {
      after = "";
      prevWasText = false;
      continue;
    }
    if (step.kind === "text" && step.body) {
      if (prevWasText && step.at === prevAt) {
        after += step.body;
      } else {
        if (after.trim()) after += "\n\n";
        after += step.body;
      }
      prevWasText = true;
      prevAt = step.at;
      continue;
    }
    prevWasText = false;
  }
  return after.trim();
}

/** Deduplicates agents waiting across multiple issues while keeping oldest-first order. */
export function waitingAgentNames(
  waiters: readonly TalkWaiter[] | undefined,
  translate: TranslateFn = defaultT,
): string[] {
  if (!waiters || waiters.length === 0) return [];
  const seen = new Set<string>();
  const names: string[] = [];
  for (const waiter of waiters) {
    const key = waiter.agent_id || waiter.agent_name;
    if (!key || seen.has(key)) continue;
    seen.add(key);
    names.push(waiter.agent_name || translate("common.agent"));
  }
  return names;
}

/** Builds the calm waiting line ("Waiting for Helium-1", or joined list for several agents). */
export function waitingLineText(
  waiters: readonly TalkWaiter[] | undefined,
  translate: TranslateFn = defaultT,
): string {
  const names = waitingAgentNames(waiters, translate);
  if (names.length === 0) return "";
  return translate("agents.talk.waitingFor", { names: listText(names) });
}

interface TalkLiveLineProps {
  workspaceId: string;
  job: AgentJob | null;
  sending: boolean;
  waitingFor?: readonly TalkWaiter[];
  onStop?: () => void;
  stopping?: boolean;
  onOpenRun?: (jobId: string) => void;
  showStreamingText?: boolean;
  className?: string;
}

/**
 * Shared calm live status line for a talk across canvas card, wide talk, and phone.
 * Clicking the line toggles folded live steps; screen readers hear start and end only.
 */
export function TalkLiveLine({
  workspaceId,
  job,
  sending,
  waitingFor,
  onStop,
  stopping = false,
  onOpenRun,
  showStreamingText = true,
  className,
}: TalkLiveLineProps) {
  const open = isTalkJobOpen(job);
  const jobActive = sending || open;
  const waitingLine = waitingLineText(waitingFor);
  const hasWaiters = waitingLine.length > 0;
  const active = jobActive || hasWaiters;
  const [stepsOpen, setStepsOpen] = useState(false);
  const [announcement, setAnnouncement] = useState("");
  const prevJobActiveRef = useRef(jobActive);
  const now = useSecond(jobActive && (sending || job?.state === "running"));

  useEffect(() => {
    if (prevJobActiveRef.current !== jobActive) {
      setAnnouncement(
        jobActive ? defaultT("agents.live.started") : defaultT("agents.live.finished"),
      );
      prevJobActiveRef.current = jobActive;
      if (!jobActive) setStepsOpen(false);
    }
  }, [jobActive]);

  const stepsQuery = useJobSteps(job?.id, Boolean(job && (open || stepsOpen)));
  const steps = stepsQuery.data ?? [];

  const pairedRows = useMemo(() => pairSteps(steps).rows.slice(-5), [steps]);
  const streaming = useMemo(
    () => (showStreamingText && job?.state === "running" ? liveAnswerText(steps) : ""),
    [job?.state, showStreamingText, steps],
  );
  const line = liveLineText({ job, steps, sending, now });

  const tone =
    sending && !open ? "running" : job ? jobStateTone(job.state, job.runner_away) : "idle";
  const shouldPulse =
    (sending && !open) || Boolean(job && job.state === "running" && !job.runner_away);

  return (
    <>
      <span className="sr-only" aria-live="polite" aria-atomic="true">
        {announcement}
      </span>

      {active && (
        <div className={cn("min-w-0", className)}>
          {jobActive && (
            <>
              {streaming && (
                <div className="mb-2 min-w-0 text-sm leading-6">
                  <Markdown value={streaming} workspaceId={workspaceId} />
                </div>
              )}

              <div className="flex min-h-8 min-w-0 items-center gap-2">
                <button
                  type="button"
                  disabled={!job}
                  aria-expanded={job ? stepsOpen : undefined}
                  onClick={() => {
                    if (job) setStepsOpen((v) => !v);
                  }}
                  className={cn(
                    "flex min-h-8 min-w-0 flex-1 items-center gap-2 rounded-lg px-2 py-1 text-left text-muted-foreground text-[13px] transition-colors",
                    job && "hover:bg-muted/60 hover:text-foreground",
                  )}
                >
                  <StatusDot tone={tone} pulse={shouldPulse} />
                  <span className="min-w-0 flex-1 truncate tabular-nums">{line}</span>
                  {job &&
                    (stepsOpen ? (
                      <ChevronUp aria-hidden="true" className="size-3.5 shrink-0" />
                    ) : (
                      <ChevronDown aria-hidden="true" className="size-3.5 shrink-0" />
                    ))}
                </button>

                {open && onStop && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    pending={stopping}
                    onClick={onStop}
                    className="shrink-0 text-muted-foreground hover:text-foreground"
                  >
                    {defaultT("agents.composer.stop")}
                  </Button>
                )}
              </div>

              {job && stepsOpen && (
                <div className="mt-1.5 overflow-hidden rounded-[12px] border bg-[color-mix(in_oklab,var(--muted)_40%,var(--background))] px-3 py-2">
                  {pairedRows.length === 0 ? (
                    <p className="py-1 text-muted-foreground text-[13px]">
                      {defaultT("agents.empty.steps")}
                    </p>
                  ) : (
                    <ul className="grid">
                      {pairedRows.map((row) => {
                        const isTool = row.step.kind === "tool";
                        const label = isTool
                          ? formatToolCall(row.step.title, row.step.body).label
                          : row.step.title || row.step.body;
                        const diff = parseDiffStat(
                          isTool ? `${row.step.title} ${row.result?.body ?? ""}` : label,
                        );
                        const meta = diff
                          ? `+${diff.added} −${diff.removed}`
                          : formatStepDuration(row.ms);
                        const Icon = row.failed
                          ? X
                          : isTool
                            ? toolIcons[toolKind(row.step.title)]
                            : FileText;
                        return (
                          <li
                            key={`${row.seq}-${row.step.attempt}`}
                            className="flex h-[28px] min-w-0 items-center gap-2 text-[13px]"
                          >
                            <Icon
                              aria-hidden="true"
                              className={cn(
                                "size-3.5 shrink-0",
                                row.failed ? "text-[var(--tag-red)]" : "text-muted-foreground",
                              )}
                            />
                            <span
                              className={cn(
                                "min-w-0 flex-1 truncate",
                                row.failed && "text-[var(--tag-red)]",
                              )}
                            >
                              {label}
                            </span>
                            {meta && (
                              <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
                                {meta}
                              </span>
                            )}
                          </li>
                        );
                      })}
                    </ul>
                  )}
                  {onOpenRun && (
                    <div className="flex justify-end pt-1">
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        onClick={() => onOpenRun(job.id)}
                      >
                        {defaultT("agents.talk.openRun")}
                      </Button>
                    </div>
                  )}
                </div>
              )}
            </>
          )}

          {hasWaiters && (
            <div
              role="status"
              data-talk-waiting=""
              className={cn(
                "flex min-h-8 min-w-0 items-start gap-2 py-1 text-muted-foreground text-[13px] leading-5",
                jobActive ? "mt-1 px-2" : "px-0",
              )}
            >
              <StatusDot tone="waiting" className="mt-[6.5px]" />
              <span className="min-w-0 flex-1 break-words">{waitingLine}</span>
            </div>
          )}
        </div>
      )}
    </>
  );
}
