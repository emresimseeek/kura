import { Link } from "@tanstack/react-router";
import { useVirtualizer } from "@tanstack/react-virtual";
import { Check, Copy, MessageSquare, X } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import {
  useAgentJobs,
  useJob,
  useJobSteps,
  useJobSummary,
  useMessageJob,
  useOrderProjectBuilds,
  usePostTalkMessage,
  useProjectBuilds,
  useProjectJobs,
  useRetryJob,
  useStopJob,
  useTalkJobs,
} from "@/api/runners";
import type { AgentBuild, AgentJob, AgentJobState, Issue, JobStep, TeamNode } from "@/api/types";
import { Choice } from "@/components/choice";
import { Markdown } from "@/components/editor";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { ScrollArea } from "@/components/layout";
import { useMinute } from "@/components/relative-time";
import { Button } from "@/components/ui/button";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet";
import { t } from "@/i18n";
import { copyText } from "@/lib/clipboard";
import { formatClockTime, formatCompact } from "@/lib/format";
import { cn } from "@/lib/utils";
import { BuildsList, sortBuilds } from "./builds-list";
import { AgentComposer } from "./composer";
import { JobSummaryPanel } from "./job-summary";
import {
  buildTimelineSegments,
  formatOffset,
  formatStepDuration,
  parseDiffStat,
  splitStepTitle,
} from "./logic";
import {
  type DisplayEntry,
  foldPrepRows,
  formatEffortLabel,
  formatToolCall,
  pairSteps,
  parseJsonValue,
  type StepDisplayRow,
  toolKind,
} from "./run-steps";
import {
  jobReasonLabel,
  jobStateLabel,
  jobStateTone,
  jobWaitText,
  programDisplayName,
  StatusDot,
} from "./status";
import { toolIcons } from "./tool-icons";
import {
  AllowPathDialog,
  ChooseRepoDialog,
  FreshRetryDialog,
  WaitCauseAction,
} from "./wait-cause-actions";

interface RunViewProps {
  workspaceId: string;
  slug: string;
  projectId: string;
  projectKey: string;
  node: TeamNode;
  selectedJobId?: string;
  onSelectJob: (jobId: string) => void;
  issues: readonly Issue[];
  talkJob: AgentJob | null;
  canWrite: boolean;
  canManage: boolean;
  readOnly?: boolean;
}

const virtualizeThreshold = 200;
const wideMediaQuery = "(min-width: 64rem)";

function useIsWide(): boolean {
  const [isWide, setIsWide] = useState(() =>
    typeof window !== "undefined" && typeof window.matchMedia === "function"
      ? window.matchMedia(wideMediaQuery).matches
      : true,
  );
  useEffect(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") return;
    const media = window.matchMedia(wideMediaQuery);
    const onChange = () => setIsWide(media.matches);
    onChange();
    media.addEventListener("change", onChange);
    return () => media.removeEventListener("change", onChange);
  }, []);
  return isWide;
}

/** Run screen matching D-run-dark.png / D-run-light.png with live steps and virtualization. */
export function RunView({
  workspaceId,
  slug,
  projectId,
  projectKey,
  node,
  selectedJobId,
  onSelectJob,
  issues,
  talkJob,
  canWrite,
  canManage,
  readOnly = false,
}: RunViewProps) {
  useMinute();
  const isWide = useIsWide();
  const talkJobs = useTalkJobs(projectId, node.agent_id, !readOnly);
  const explicitJob = useJob(selectedJobId);
  const buildsQuery = useProjectBuilds(projectId);
  const orderBuilds = useOrderProjectBuilds(projectId);
  const stop = useStopJob();
  const retry = useRetryJob();
  const sendMsg = useMessageJob();
  const postTalk = usePostTalkMessage(projectId, node.agent_id);
  const [draft, setDraft] = useState("");
  const [selection, setSelection] = useState<{ jobId: string; seq: number } | null>(null);
  const [detailOpen, setDetailOpen] = useState(false);
  const [expandedPreps, setExpandedPreps] = useState<ReadonlySet<number>>(() => new Set());
  const [scrollRequest, setScrollRequest] = useState<{ seq: number; nonce: number } | null>(null);
  const [freshOpen, setFreshOpen] = useState(false);
  const [allowPathOpen, setAllowPathOpen] = useState(false);
  const [chooseRepoOpen, setChooseRepoOpen] = useState(false);
  const [jobsScope, setJobsScope] = useState<"agent" | "project">("agent");
  const [jobsState, setJobsState] = useState<string>("");
  const listContainerRef = useRef<HTMLDivElement>(null);
  const buildsRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (isWide) setDetailOpen(false);
  }, [isWide]);

  const agentJobsQuery = useAgentJobs(node.agent_id, jobsState || undefined, jobsScope === "agent");
  const projectJobsQuery = useProjectJobs(
    projectId,
    jobsState || undefined,
    jobsScope === "project",
  );
  const activeJobsListQuery = jobsScope === "agent" ? agentJobsQuery : projectJobsQuery;
  const historyJobs = useMemo(
    () => activeJobsListQuery.data?.pages.flatMap((p) => p.jobs) ?? [],
    [activeJobsListQuery.data],
  );

  const jobs = useMemo(() => {
    const map = new Map<string, AgentJob>();
    if (explicitJob.data && explicitJob.data.project_id === projectId) {
      map.set(explicitJob.data.id, explicitJob.data);
    }
    if (talkJob) map.set(talkJob.id, talkJob);
    for (const item of talkJobs.data ?? []) map.set(item.id, item);
    for (const item of agentJobsQuery.data?.pages.flatMap((p) => p.jobs) ?? []) {
      if (item.project_id === projectId) map.set(item.id, item);
    }
    return [...map.values()].sort((a, b) => b.created_at - a.created_at);
  }, [agentJobsQuery.data, explicitJob.data, projectId, talkJob, talkJobs.data]);

  const activeJob =
    (selectedJobId ? jobs.find((item) => item.id === selectedJobId) : undefined) ?? jobs[0] ?? null;

  const activeIsOpen = Boolean(
    activeJob &&
      (activeJob.state === "running" ||
        activeJob.state === "queued" ||
        activeJob.state === "waiting"),
  );
  const activeIsEnded = Boolean(activeJob && !activeIsOpen);
  const selectedSeq =
    activeJob && selection && selection.jobId === activeJob.id ? selection.seq : null;

  const stepsQuery = useJobSteps(activeJob?.id, Boolean(activeJob));
  const summaryQuery = useJobSummary(activeJob?.id, activeIsEnded);
  const steps = stepsQuery.data ?? [];
  const projectBuilds = buildsQuery.data ?? [];
  const visibleBuilds = useMemo(() => {
    if (!activeJob) return [];
    const own = projectBuilds.filter((b) => b.job_id === activeJob.id);
    if (canManage) {
      // Include sibling waiting builds of the project so managers can reorder the queue.
      const ownIds = new Set(own.map((b) => b.id));
      const otherWaiting = projectBuilds.filter((b) => b.state === "waiting" && !ownIds.has(b.id));
      if (otherWaiting.length > 0) return [...own, ...otherWaiting];
    }
    return own;
  }, [activeJob, canManage, projectBuilds]);

  const handleMoveWaiting = (build: AgentBuild, dir: -1 | 1) => {
    const ordered = sortBuilds(visibleBuilds).filter((b) => b.state === "waiting" && b.issue_id);
    const issueIds: string[] = [];
    for (const item of ordered) {
      if (item.issue_id && !issueIds.includes(item.issue_id)) issueIds.push(item.issue_id);
    }
    const idx = build.issue_id ? issueIds.indexOf(build.issue_id) : -1;
    const target = idx + dir;
    if (idx === -1 || target < 0 || target >= issueIds.length) return;
    const next = issueIds.slice();
    const [moved] = next.splice(idx, 1);
    if (!moved) return;
    next.splice(target, 0, moved);
    orderBuilds.mutate(next);
  };

  const linkedIssue = activeJob?.issue_id
    ? issues.find((item) => item.id === activeJob.issue_id)
    : undefined;

  const { rows, seqToRowSeq } = useMemo(() => pairSteps(steps), [steps]);
  const displayEntries = useMemo(() => foldPrepRows(rows), [rows]);
  const rowSeqToPrepSeq = useMemo(() => {
    const map = new Map<number, number>();
    for (const entry of displayEntries) {
      if (entry.kind === "prep") {
        for (const r of entry.rows) map.set(r.seq, entry.seq);
      }
    }
    return map;
  }, [displayEntries]);

  const selectedRow = useMemo(() => {
    if (selectedSeq !== null) {
      const mapped = seqToRowSeq.get(selectedSeq) ?? selectedSeq;
      const found = rows.find((item) => item.seq === mapped);
      if (found) return found;
    }
    // Ended jobs show Result by default instead of opening a failed step automatically.
    if (activeIsEnded) return null;
    // Match D-run drawing: pick the newest failed row or error by default on desktop when one exists.
    return [...rows].reverse().find((item) => item.failed) ?? null;
  }, [activeIsEnded, rows, selectedSeq, seqToRowSeq]);

  useEffect(() => {
    if (!scrollRequest || displayEntries.length > virtualizeThreshold) return;
    const container = listContainerRef.current;
    if (!container) return;
    const target = container.querySelector<HTMLElement>(`[data-step-seq="${scrollRequest.seq}"]`);
    target?.scrollIntoView({ block: "nearest" });
  }, [displayEntries.length, scrollRequest]);

  const now = Date.now();
  const segments = useMemo(
    () => (activeJob ? buildTimelineSegments(steps, activeJob, now) : []),
    [activeJob, now, steps],
  );

  if (explicitJob.isError && !activeJob) {
    return <ErrorState error={explicitJob.error} onRetry={() => void explicitJob.refetch()} />;
  }

  if (!activeJob) {
    return (
      <div className="flex flex-1 items-center justify-center p-8 text-center text-muted-foreground text-sm">
        {talkJobs.isLoading || explicitJob.isLoading || agentJobsQuery.isLoading
          ? t("common.loading")
          : t("agents.empty.runs", { name: node.role })}
      </div>
    );
  }

  const startAt = activeJob.started_at ?? activeJob.created_at;
  const endAt = activeJob.ended_at ?? now;
  const midAt = startAt + Math.round((endAt - startAt) / 2);
  const startLabel = formatClockTime(startAt);
  const midLabel = formatClockTime(midAt);
  const endLabel = activeJob.ended_at ? formatClockTime(activeJob.ended_at) : t("agents.run.now");
  const sameMinuteRun = Boolean(activeJob.ended_at && startLabel === endLabel);
  const isJobOpen =
    activeJob.state === "running" || activeJob.state === "queued" || activeJob.state === "waiting";
  const canStop = canWrite && isJobOpen;
  const canSendMessage = canWrite && (isJobOpen || Boolean(activeJob.talk_id));
  const composerPlaceholder = isJobOpen
    ? t("agents.composer.placeholderWorking", { name: node.role })
    : activeJob.talk_id
      ? t("agents.composer.placeholder", { name: node.role })
      : t("agents.composer.placeholderEnded");
  const canRetry =
    canWrite &&
    (activeJob.state === "waiting" ||
      activeJob.state === "failed" ||
      activeJob.state === "stopped" ||
      activeJob.state === "canceled");
  const canFreshRetry = canRetry && Boolean(activeJob.issue_id);
  const waitText = jobWaitText(activeJob);

  const selectFromBar = (rawSeq: number) => {
    const rowSeq = seqToRowSeq.get(rawSeq) ?? rawSeq;
    const prepSeq = rowSeqToPrepSeq.get(rowSeq);
    if (prepSeq !== undefined) {
      setExpandedPreps((prev) => {
        if (prev.has(prepSeq)) return prev;
        const next = new Set(prev);
        next.add(prepSeq);
        return next;
      });
    }
    setSelection({ jobId: activeJob.id, seq: rowSeq });
    if (!isWide) setDetailOpen(true);
    setScrollRequest((prev) => ({ seq: rowSeq, nonce: (prev?.nonce ?? 0) + 1 }));
  };

  const togglePrep = (prepSeq: number) => {
    setExpandedPreps((prev) => {
      const next = new Set(prev);
      if (next.has(prepSeq)) next.delete(prepSeq);
      else next.add(prepSeq);
      return next;
    });
  };

  const selectFromList = (rowSeq: number) => {
    setSelection({ jobId: activeJob.id, seq: rowSeq });
    if (!isWide) setDetailOpen(true);
  };

  const scrollToBuilds = () => {
    buildsRef.current?.scrollIntoView({ block: "nearest", behavior: "smooth" });
  };

  const modelEffort = [
    activeJob.program ? programDisplayName(activeJob.program) : "",
    activeJob.model,
    activeJob.effort ? formatEffortLabel(activeJob.effort) : "",
  ]
    .filter(Boolean)
    .join(" · ");

  const handleSend = async () => {
    const sent = draft;
    const body = sent.trim();
    if (!body) return;
    if (isJobOpen) {
      await sendMsg.mutateAsync({ id: activeJob.id, body });
    } else if (activeJob.talk_id) {
      const nextJob = await postTalk.mutateAsync(body);
      onSelectJob(nextJob.id);
    } else {
      return;
    }
    setDraft((current) => (current === sent ? "" : current));
  };

  return (
    <div className="flex min-h-0 flex-1 flex-col max-lg:overflow-y-auto">
      {/* Header + timeline */}
      <div className="shrink-0 px-6 pt-3.5 max-md:px-4">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
          <h1 className="min-w-0 flex-1 truncate font-semibold text-lg leading-[26px]">
            {linkedIssue?.title ||
              activeJob.talk_title ||
              waitText ||
              t("agents.run.titleFallback")}
          </h1>
          <div className="ml-auto flex shrink-0 items-center gap-2">
            {jobs.length > 1 && (
              <Choice
                label={t("agents.run.chooseJob")}
                className="h-8 w-40 shrink-0 data-[size=default]:h-8 max-md:hidden"
                value={activeJob.id}
                options={jobs.map((job) => ({
                  value: job.id,
                  label: `${formatClockTime(job.created_at)} · ${t(`agents.state.${job.state}`)}`,
                }))}
                onChange={onSelectJob}
              />
            )}
            {activeJob.wait_cause === "leak" && canManage && (
              <Button
                variant="outline"
                size="sm"
                className="shrink-0 max-md:h-9"
                onClick={() => setAllowPathOpen(true)}
              >
                {t("agents.run.wait.allowPath")}
              </Button>
            )}
            {activeJob.wait_cause === "repo" && canWrite && linkedIssue && (
              <Button
                variant="outline"
                size="sm"
                className="shrink-0 max-md:h-9"
                onClick={() => setChooseRepoOpen(true)}
              >
                {t("agents.run.wait.chooseRepo")}
              </Button>
            )}
            {canFreshRetry && (
              <Button
                variant="outline"
                size="sm"
                pending={
                  retry.isPending &&
                  typeof retry.variables !== "string" &&
                  Boolean(retry.variables.fresh)
                }
                disabled={retry.isPending}
                className="shrink-0 max-md:h-9"
                onClick={() => setFreshOpen(true)}
              >
                {t("agents.composer.retryFresh")}
              </Button>
            )}
            {canRetry && (
              <Button
                variant="outline"
                size="sm"
                pending={retry.isPending && typeof retry.variables === "string"}
                disabled={retry.isPending}
                className="shrink-0 max-md:h-9"
                onClick={() =>
                  retry.mutate(activeJob.id, { onSuccess: (next) => onSelectJob(next.id) })
                }
              >
                {t("agents.composer.retry")}
              </Button>
            )}
            {canStop && (
              <Button
                variant="outline"
                size="sm"
                pending={stop.isPending}
                className="shrink-0 max-md:h-9"
                onClick={() => stop.mutate(activeJob.id)}
              >
                {t("agents.composer.stop")}
              </Button>
            )}
          </div>
        </div>

        <div className="mt-1 flex flex-wrap items-center gap-x-4 gap-y-1.5 text-muted-foreground text-[13px]">
          {linkedIssue && (
            <Link
              to="/w/$slug/issue/$key"
              params={{ slug, key: linkedIssue.key }}
              className="tabular-nums underline-offset-4 hover:text-foreground hover:underline"
            >
              {linkedIssue.key}
            </Link>
          )}
          {activeJob.branch && (
            <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-[11.5px] text-foreground">
              {activeJob.branch}
            </code>
          )}
          {activeJob.reason && (
            <span>{t("agents.run.reason", { reason: jobReasonLabel(activeJob.reason) })}</span>
          )}
          <span className="inline-flex items-center gap-2 text-foreground">
            <StatusDot tone={jobStateTone(activeJob.state, activeJob.runner_away)} />
            {jobStateLabel(activeJob, now)}
          </span>
          {modelEffort && <span className="truncate">{modelEffort}</span>}
          {activeJob.tokens_used > 0 && (
            <span className="tabular-nums">
              {t("agents.run.tokens", { tokens: formatCompact(activeJob.tokens_used) })}
            </span>
          )}
          {rows.length > virtualizeThreshold && (
            <span className="tabular-nums">
              {t("agents.run.virtualized", { count: rows.length })}
            </span>
          )}
        </div>

        {activeJob.runner_away &&
          activeJob.wait_cause !== "runner_paused" &&
          activeJob.wait_cause !== "runner_away" && (
            <p className="mt-1.5 text-[var(--tag-amber)] text-[13px]">
              {t("agents.run.runnerAway")}
            </p>
          )}
        {activeJob.wait_cause && waitText && (
          <p className="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-[var(--tag-amber)] text-[13px]">
            <span>{waitText}</span>
            <WaitCauseAction job={activeJob} slug={slug} projectKey={projectKey} />
          </p>
        )}

        <fieldset
          aria-label={t("agents.run.timelineLabel")}
          className="mt-4 mb-2 flex h-3.5 min-w-0 gap-0.5 border-0 p-0"
        >
          {segments.length === 0 ? (
            <span className="h-full flex-1 rounded-[3px] bg-[color-mix(in_oklab,var(--foreground)_10%,transparent)]" />
          ) : (
            segments.map((seg) => {
              const isSelected =
                selectedRow !== null &&
                seg.seqs.some((s) => (seqToRowSeq.get(s) ?? s) === selectedRow.seq);
              return (
                <button
                  key={seg.seq}
                  type="button"
                  title={seg.title}
                  aria-pressed={isSelected}
                  onClick={() => selectFromBar(seg.seq)}
                  style={{ flex: seg.weight }}
                  className={cn(
                    "relative h-full rounded-[3px] transition-opacity hover:opacity-80",
                    seg.tone === "text" &&
                      "bg-[color-mix(in_oklab,var(--foreground)_16%,transparent)]",
                    seg.tone === "tool" &&
                      "bg-[color-mix(in_oklab,var(--foreground)_46%,transparent)]",
                    seg.tone === "error" && "bg-[var(--tag-red)]",
                    seg.tone === "active" && "bg-[var(--tag-green)]",
                    isSelected &&
                      "after:absolute after:inset-x-0 after:-bottom-1 after:h-0.5 after:rounded-full after:bg-foreground",
                  )}
                />
              );
            })
          )}
        </fieldset>
        <div className="flex justify-between text-muted-foreground text-xs tabular-nums">
          <span>{startLabel}</span>
          {sameMinuteRun && activeJob.ended_at ? (
            <span>{formatStepDuration(Math.max(1000, activeJob.ended_at - startAt))}</span>
          ) : (
            <>
              <span className="max-sm:hidden">{midLabel}</span>
              <span>{endLabel}</span>
            </>
          )}
        </div>
        {visibleBuilds.length > 0 && (
          <div id="job-builds" ref={buildsRef} className="mt-3">
            <div className="mb-1 text-muted-foreground text-xs">{t("agents.runners.builds")}</div>
            <BuildsList
              builds={visibleBuilds}
              showIssueKey={canManage}
              fold
              onMoveWaiting={canManage ? handleMoveWaiting : undefined}
              reorderPending={orderBuilds.isPending}
              now={now}
            />
          </div>
        )}
      </div>

      {/* Steps list + right detail pane */}
      <div className="mt-3.5 flex min-h-0 flex-1 overflow-hidden border-t max-lg:w-full max-lg:min-w-0 max-lg:flex-none max-lg:overflow-visible">
        <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden max-lg:w-full max-lg:flex-none max-lg:overflow-visible">
          {activeIsEnded && (
            <div className="w-full min-w-0 shrink-0 border-b px-4 py-3 lg:hidden">
              <JobSummaryPanel
                slug={slug}
                summary={summaryQuery.data}
                isPending={summaryQuery.isPending}
                isError={summaryQuery.isError}
                error={summaryQuery.error}
                onRetry={() => void summaryQuery.refetch()}
                onOpenBuilds={visibleBuilds.length > 0 ? scrollToBuilds : undefined}
                fold
              />
            </div>
          )}
          {stepsQuery.isError ? (
            <ErrorState
              error={stepsQuery.error}
              onRetry={() => void stepsQuery.refetch()}
              className="py-8"
            />
          ) : rows.length === 0 ? (
            <p className="px-6 py-8 text-muted-foreground text-sm">
              {stepsQuery.isPending ? t("common.loading") : t("agents.empty.steps")}
            </p>
          ) : displayEntries.length > virtualizeThreshold ? (
            <VirtualizedStepList
              workspaceId={workspaceId}
              entries={displayEntries}
              expandedPreps={expandedPreps}
              onTogglePrep={togglePrep}
              startedAt={startAt}
              selectedSeq={selectedRow?.seq ?? null}
              scrollRequest={scrollRequest}
              onSelect={selectFromList}
            />
          ) : isWide ? (
            <ScrollArea>
              <div ref={listContainerRef} className="px-2.5 py-2 max-md:px-1">
                {displayEntries.map((entry) =>
                  entry.kind === "prep" ? (
                    <PrepGroupRows
                      key={`prep-${entry.seq}`}
                      workspaceId={workspaceId}
                      entry={entry}
                      expanded={expandedPreps.has(entry.seq)}
                      onToggle={() => togglePrep(entry.seq)}
                      startedAt={startAt}
                      selectedSeq={selectedRow?.seq ?? null}
                      onSelect={selectFromList}
                    />
                  ) : (
                    <StepRow
                      key={`${entry.row.seq}-${entry.row.step.attempt}`}
                      workspaceId={workspaceId}
                      row={entry.row}
                      startedAt={startAt}
                      selected={selectedRow?.seq === entry.row.seq}
                      onSelect={() => selectFromList(entry.row.seq)}
                    />
                  ),
                )}
              </div>
            </ScrollArea>
          ) : (
            <div ref={listContainerRef} className="px-2.5 py-2 max-md:px-1">
              {displayEntries.map((entry) =>
                entry.kind === "prep" ? (
                  <PrepGroupRows
                    key={`prep-${entry.seq}`}
                    workspaceId={workspaceId}
                    entry={entry}
                    expanded={expandedPreps.has(entry.seq)}
                    onToggle={() => togglePrep(entry.seq)}
                    startedAt={startAt}
                    selectedSeq={selectedRow?.seq ?? null}
                    onSelect={selectFromList}
                  />
                ) : (
                  <StepRow
                    key={`${entry.row.seq}-${entry.row.step.attempt}`}
                    workspaceId={workspaceId}
                    row={entry.row}
                    startedAt={startAt}
                    selected={selectedRow?.seq === entry.row.seq}
                    onSelect={() => selectFromList(entry.row.seq)}
                  />
                ),
              )}
            </div>
          )}
        </div>

        {(selectedRow || activeIsEnded) && (
          <aside className="w-[clamp(320px,26vw,520px)] shrink-0 overflow-y-auto border-l px-5 py-3.5 max-lg:hidden">
            {selectedRow ? (
              <StepDetail
                workspaceId={workspaceId}
                row={selectedRow}
                onClose={() => {
                  setSelection(null);
                  setDetailOpen(false);
                }}
              />
            ) : (
              <JobSummaryPanel
                slug={slug}
                summary={summaryQuery.data}
                isPending={summaryQuery.isPending}
                isError={summaryQuery.isError}
                error={summaryQuery.error}
                onRetry={() => void summaryQuery.refetch()}
                onOpenBuilds={visibleBuilds.length > 0 ? scrollToBuilds : undefined}
              />
            )}
          </aside>
        )}
      </div>

      {/* Live message composer */}
      <div className="shrink-0 px-6 pt-4 pb-6 max-md:px-4 max-md:pb-5">
        {!readOnly && (
          <AgentComposer
            workspaceId={workspaceId}
            compact
            placeholder={composerPlaceholder}
            value={draft}
            onChange={setDraft}
            onSend={handleSend}
            pending={sendMsg.isPending || postTalk.isPending}
            disabled={!canSendMessage}
            error={sendMsg.error ?? postTalk.error}
          />
        )}

        <details className="mt-3 border-t pt-2.5">
          <summary className="cursor-pointer select-none text-muted-foreground text-xs hover:text-foreground">
            {t("agents.run.jobs.heading")}
          </summary>
          <div className="mt-2 grid gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <div className="flex items-center gap-1 rounded-md border p-0.5 text-xs">
                <button
                  type="button"
                  onClick={() => setJobsScope("agent")}
                  className={cn(
                    "rounded px-2 py-1",
                    jobsScope === "agent"
                      ? "bg-muted font-medium text-foreground"
                      : "text-muted-foreground hover:text-foreground",
                  )}
                >
                  {t("agents.run.jobs.scopeAgent")}
                </button>
                <button
                  type="button"
                  onClick={() => setJobsScope("project")}
                  className={cn(
                    "rounded px-2 py-1",
                    jobsScope === "project"
                      ? "bg-muted font-medium text-foreground"
                      : "text-muted-foreground hover:text-foreground",
                  )}
                >
                  {t("agents.run.jobs.scopeProject")}
                </button>
              </div>
              <Choice
                label={t("agents.run.jobs.heading")}
                className="h-8 w-40 data-[size=default]:h-8"
                value={jobsState || "__all__"}
                options={[
                  { value: "__all__", label: t("agents.run.jobs.filterAll") },
                  ...(
                    [
                      "queued",
                      "running",
                      "waiting",
                      "done",
                      "failed",
                      "stopped",
                      "canceled",
                    ] as AgentJobState[]
                  ).map((st) => ({ value: st, label: t(`agents.state.${st}`) })),
                ]}
                onChange={(val) => setJobsState(val === "__all__" ? "" : val)}
              />
            </div>

            {historyJobs.length === 0 ? (
              <p className="text-muted-foreground text-xs">
                {activeJobsListQuery.isPending ? t("common.loading") : t("agents.run.jobs.empty")}
              </p>
            ) : (
              <ul className="max-h-56 divide-y overflow-y-auto border-t">
                {historyJobs.map((job) => {
                  const iss = job.issue_id ? issues.find((i) => i.id === job.issue_id) : undefined;
                  return (
                    <li key={job.id}>
                      <button
                        type="button"
                        onClick={() => onSelectJob(job.id)}
                        className={cn(
                          "flex min-h-9 w-full items-center gap-2.5 px-1 py-1.5 text-left text-xs hover:bg-muted/60",
                          job.id === activeJob.id && "bg-muted",
                        )}
                      >
                        <StatusDot tone={jobStateTone(job.state, job.runner_away)} />
                        <span className="shrink-0 tabular-nums text-muted-foreground">
                          {iss?.key ?? (job.talk_id ? t("agents.tab.talk") : "—")}
                        </span>
                        <span className="min-w-0 flex-1 truncate">
                          {iss?.title ||
                            job.talk_title ||
                            jobWaitText(job) ||
                            t("agents.run.titleFallback")}
                        </span>
                        {job.program && (
                          <span className="shrink-0 text-muted-foreground max-sm:hidden">
                            {programDisplayName(job.program)}
                          </span>
                        )}
                        <span className="shrink-0 text-muted-foreground">
                          {t(`agents.state.${job.state}`)}
                        </span>
                        <WaitCauseAction
                          job={job}
                          slug={slug}
                          projectKey={projectKey}
                          className="max-sm:hidden"
                        />
                        <span className="shrink-0 tabular-nums text-muted-foreground">
                          {formatClockTime(job.created_at, now)}
                        </span>
                      </button>
                    </li>
                  );
                })}
              </ul>
            )}

            {activeJobsListQuery.hasNextPage && (
              <div>
                <Button
                  type="button"
                  variant="outline"
                  size="xs"
                  pending={activeJobsListQuery.isFetchingNextPage}
                  onClick={() => void activeJobsListQuery.fetchNextPage()}
                >
                  {t("agents.run.jobs.loadMore")}
                </Button>
              </div>
            )}
          </div>
        </details>
      </div>

      <FreshRetryDialog
        open={freshOpen}
        onOpenChange={setFreshOpen}
        issueKey={linkedIssue?.key ?? activeJob.id}
        onConfirm={async () => {
          const next = await retry.mutateAsync({ id: activeJob.id, fresh: true });
          onSelectJob(next.id);
        }}
      />
      <AllowPathDialog open={allowPathOpen} onOpenChange={setAllowPathOpen} projectId={projectId} />
      {linkedIssue && chooseRepoOpen && (
        <ChooseRepoDialog
          open
          onOpenChange={setChooseRepoOpen}
          projectId={projectId}
          issueId={linkedIssue.id}
          currentRepoId={linkedIssue.repo_id}
          currentRepoNone={linkedIssue.repo_none}
        />
      )}

      {/* Mobile step detail sheet */}
      <Sheet open={!isWide && detailOpen && selectedRow !== null} onOpenChange={setDetailOpen}>
        <SheetContent
          side="right"
          showCloseButton={false}
          className="w-[min(372px,92vw)] overflow-y-auto p-5 lg:hidden"
        >
          <SheetHeader className="sr-only">
            <SheetTitle>{t("agents.run.detail")}</SheetTitle>
            <SheetDescription>{selectedRow ? stepRowHeading(selectedRow) : ""}</SheetDescription>
          </SheetHeader>
          {selectedRow && (
            <StepDetail
              workspaceId={workspaceId}
              row={selectedRow}
              onClose={() => setDetailOpen(false)}
            />
          )}
        </SheetContent>
      </Sheet>
    </div>
  );
}

function PrepGroupRows({
  workspaceId,
  entry,
  expanded,
  onToggle,
  startedAt,
  selectedSeq,
  onSelect,
}: {
  workspaceId: string;
  entry: Extract<DisplayEntry, { kind: "prep" }>;
  expanded: boolean;
  onToggle: () => void;
  startedAt: number;
  selectedSeq: number | null;
  onSelect: (seq: number) => void;
}) {
  const first = entry.rows[0];
  const offset = first ? formatOffset(first.step.at - startedAt) : "";
  const rightMeta = formatStepDuration(entry.ms);
  return (
    <div>
      <button
        type="button"
        aria-expanded={expanded}
        onClick={onToggle}
        className="flex min-h-[34px] w-full items-start gap-3 rounded-lg px-3.5 py-[7px] text-left text-muted-foreground transition-colors hover:bg-muted/50 hover:text-foreground max-md:gap-2.5 max-md:py-2"
      >
        <span className="w-[34px] shrink-0 pt-0.5 text-xs tabular-nums">{offset}</span>
        <span className="min-w-0 flex-1 truncate text-sm leading-5">
          {t("agents.run.prepared", { count: entry.rows.length })}
        </span>
        {rightMeta && <span className="shrink-0 pt-0.5 text-[13px] tabular-nums">{rightMeta}</span>}
      </button>
      {expanded &&
        entry.rows.map((row) => (
          <StepRow
            key={`${row.seq}-${row.step.attempt}`}
            workspaceId={workspaceId}
            row={row}
            startedAt={startedAt}
            selected={selectedSeq === row.seq}
            onSelect={() => onSelect(row.seq)}
          />
        ))}
    </div>
  );
}

function VirtualizedStepList({
  workspaceId,
  entries,
  expandedPreps,
  onTogglePrep,
  startedAt,
  selectedSeq,
  scrollRequest,
  onSelect,
}: {
  workspaceId: string;
  entries: readonly DisplayEntry[];
  expandedPreps: ReadonlySet<number>;
  onTogglePrep: (prepSeq: number) => void;
  startedAt: number;
  selectedSeq: number | null;
  scrollRequest: { seq: number; nonce: number } | null;
  onSelect: (seq: number) => void;
}) {
  const scrollRef = useRef<HTMLDivElement>(null);
  const virtualizer = useVirtualizer({
    count: entries.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => 36,
    getItemKey: (index) => {
      const e = entries[index];
      return e ? `${e.kind}-${e.seq}` : index;
    },
    overscan: 12,
  });

  useEffect(() => {
    if (!scrollRequest) return;
    const index = entries.findIndex((entry) =>
      entry.kind === "prep"
        ? entry.seq === scrollRequest.seq || entry.rows.some((r) => r.seq === scrollRequest.seq)
        : entry.seq === scrollRequest.seq,
    );
    if (index >= 0) virtualizer.scrollToIndex(index, { align: "center" });
  }, [entries, scrollRequest, virtualizer]);

  return (
    <div ref={scrollRef} className="h-full overflow-y-auto px-2.5 py-2 max-md:px-1">
      <div className="relative w-full" style={{ height: virtualizer.getTotalSize() }}>
        {virtualizer.getVirtualItems().map((item) => {
          const entry = entries[item.index];
          if (!entry) return null;
          return (
            <div
              key={item.key}
              data-index={item.index}
              ref={virtualizer.measureElement}
              className="absolute top-0 left-0 w-full"
              style={{ transform: `translateY(${item.start}px)` }}
            >
              {entry.kind === "prep" ? (
                <PrepGroupRows
                  workspaceId={workspaceId}
                  entry={entry}
                  expanded={expandedPreps.has(entry.seq)}
                  onToggle={() => onTogglePrep(entry.seq)}
                  startedAt={startedAt}
                  selectedSeq={selectedSeq}
                  onSelect={onSelect}
                />
              ) : (
                <StepRow
                  workspaceId={workspaceId}
                  row={entry.row}
                  startedAt={startedAt}
                  selected={selectedSeq === entry.row.seq}
                  onSelect={() => onSelect(entry.row.seq)}
                />
              )}
            </div>
          );
        })}
      </div>
    </div>
  );
}

function stepRowHeading(row: StepDisplayRow): string {
  if (row.step.kind === "tool") {
    return formatToolCall(row.step.title, row.step.body).label;
  }
  return row.step.title || t("agents.run.detail");
}

function stepIcon(step: JobStep, failed: boolean) {
  if (failed || step.kind === "error") return X;
  if (step.kind === "message") return MessageSquare;
  return step.kind === "tool" ? toolIcons[toolKind(step.title)] : null;
}

function StepRow({
  workspaceId,
  row,
  startedAt,
  selected,
  onSelect,
}: {
  workspaceId: string;
  row: StepDisplayRow;
  startedAt: number;
  selected: boolean;
  onSelect: () => void;
}) {
  const { step, result, failed, ms } = row;
  const isTool = step.kind === "tool";
  const toolDisplay = isTool ? formatToolCall(step.title, step.body) : null;
  const diffSource = isTool ? `${step.title} ${result?.body ?? ""}` : `${step.title} ${step.body}`;
  const diff = parseDiffStat(diffSource);
  const rightMeta = diff ? `+${diff.added} −${diff.removed}` : formatStepDuration(ms);
  const offset = formatOffset(step.at - startedAt);
  const isMarkdownText = step.kind === "text";
  const isText = isMarkdownText || step.kind === "result" || step.kind === "status";
  const cleanedTitle = diff ? step.title.replace(/\s+\+\d+\s+[-−]\d+$/, "") : step.title;
  const { verb, target } = toolDisplay ?? splitStepTitle(cleanedTitle);
  const Icon = stepIcon(step, failed);

  if (isMarkdownText) {
    return (
      // biome-ignore lint/a11y/useSemanticElements: Markdown output contains blocks and interactive links/buttons
      <div
        role="button"
        tabIndex={0}
        data-step-seq={row.seq}
        onClick={(event) => {
          if ((event.target as HTMLElement).closest("a, button, summary, .table-bar")) return;
          onSelect();
        }}
        onKeyDown={(event) => {
          if (event.target !== event.currentTarget) return;
          if (event.key === "Enter" || event.key === " ") {
            event.preventDefault();
            onSelect();
          }
        }}
        className={cn(
          "flex min-h-[34px] w-full cursor-pointer items-start gap-3 rounded-lg px-3.5 py-2 text-left transition-colors max-md:gap-2.5",
          selected ? "bg-muted" : "hover:bg-muted/50",
        )}
      >
        <span className="w-[34px] shrink-0 pt-0.5 text-muted-foreground text-xs tabular-nums">
          {offset}
        </span>
        <div className="min-w-0 flex-1 text-sm leading-[21px]">
          <Markdown value={step.body || step.title} workspaceId={workspaceId} />
        </div>
        {rightMeta && (
          <span className="shrink-0 pt-0.5 text-muted-foreground text-[13px] tabular-nums">
            {rightMeta}
          </span>
        )}
      </div>
    );
  }

  return (
    <button
      type="button"
      data-step-seq={row.seq}
      onClick={onSelect}
      className={cn(
        "flex min-h-[34px] w-full items-start gap-3 rounded-lg px-3.5 py-[7px] text-left transition-colors max-md:gap-2.5 max-md:py-2",
        selected ? "bg-muted" : "hover:bg-muted/50",
      )}
    >
      <span className="w-[34px] shrink-0 pt-0.5 text-muted-foreground text-xs tabular-nums">
        {offset}
      </span>
      {isText ? (
        <span className="min-w-0 flex-1 text-sm leading-[21px]">{step.body || step.title}</span>
      ) : (
        <>
          {Icon && (
            <Icon
              aria-hidden="true"
              className={cn(
                "mt-0.5 size-4 shrink-0",
                failed ? "text-[var(--tag-red)]" : "text-muted-foreground",
              )}
            />
          )}
          <span
            className={cn(
              "min-w-0 flex-1 truncate text-sm leading-5",
              failed && "text-[var(--tag-red)]",
            )}
          >
            <span className="font-medium">{verb}</span>
            {target && (
              <>
                {" "}
                <span className={failed ? undefined : "text-muted-foreground"}>{target}</span>
              </>
            )}
          </span>
        </>
      )}
      {rightMeta && (
        <span className="shrink-0 pt-0.5 text-muted-foreground text-[13px] tabular-nums">
          {rightMeta}
        </span>
      )}
    </button>
  );
}

function formatCopyText(text: string): string {
  const parsed = parseJsonValue(text);
  return parsed !== undefined ? JSON.stringify(parsed, null, 2) : text;
}

function StepDetail({
  workspaceId,
  row,
  onClose,
}: {
  workspaceId: string;
  row: StepDisplayRow;
  onClose: () => void;
}) {
  const { step, result, failed, ms } = row;
  const [copied, setCopied] = useState(false);
  const isTool = step.kind === "tool";
  const heading = stepRowHeading(row);

  const copyValue = isTool
    ? [
        heading,
        step.body ? `${t("agents.run.input")}\n${formatCopyText(step.body)}` : "",
        result?.body ? `${t("agents.run.result")}\n${formatCopyText(result.body)}` : "",
      ]
        .filter(Boolean)
        .join("\n\n")
    : [step.title, step.body ? formatCopyText(step.body) : ""].filter(Boolean).join("\n\n");

  const copy = async () => {
    setCopied(await copyText(copyValue));
  };

  return (
    <div className="grid gap-3">
      <div className="flex items-center gap-1">
        <h2 className="min-w-0 flex-1 truncate font-semibold text-sm">{heading}</h2>
        <IconButton
          label={copied ? t("agents.run.copied") : t("agents.run.copy")}
          onClick={() => void copy()}
        >
          {copied ? <Check aria-hidden="true" /> : <Copy aria-hidden="true" />}
        </IconButton>
        <IconButton label={t("agents.run.close")} onClick={onClose} className="-mr-2">
          <X aria-hidden="true" />
        </IconButton>
      </div>
      <p className="text-muted-foreground text-[13px] tabular-nums">
        {formatClockTime(step.at)}
        {ms > 0 ? `, ${formatStepDuration(ms)}` : ""}
        {isTool && failed && (
          <span className="text-[var(--tag-red)]">, {t("agents.state.failed")}</span>
        )}
      </p>

      {isTool ? (
        <>
          {step.body && (
            <div className="grid gap-1.5">
              <div className="text-muted-foreground text-xs">{t("agents.run.input")}</div>
              <FormattedBody text={step.body} />
            </div>
          )}
          {result?.body && (
            <div className="grid gap-1.5">
              <div className="text-muted-foreground text-xs">{t("agents.run.result")}</div>
              <FormattedBody text={result.body} />
            </div>
          )}
          {!step.body && !result?.body && step.title && (
            <pre className="whitespace-pre-wrap break-words rounded-[10px] bg-[color-mix(in_oklab,var(--muted)_45%,var(--background))] px-3.5 py-3 font-mono text-[12.5px] leading-5">
              {step.title}
            </pre>
          )}
        </>
      ) : step.kind === "text" ? (
        <div className="min-w-0 text-sm leading-[21px]">
          <Markdown value={step.body || step.title} workspaceId={workspaceId} />
        </div>
      ) : (
        <FormattedBody text={step.body || step.title} />
      )}
    </div>
  );
}

const textFoldLines = 20;
const textPreviewLines = 12;
const textFoldChars = 1500;
const jsonStringFoldChars = 240;
const jsonStringFoldLines = 6;
const jsonInlineMaxChars = 160;
const jsonInlineMaxEntries = 8;

function FormattedBody({ text }: { text: string }) {
  const parsed = useMemo(() => parseJsonValue(text), [text]);
  const boxClass =
    "whitespace-pre-wrap break-words rounded-[10px] bg-[color-mix(in_oklab,var(--muted)_45%,var(--background))] px-3.5 py-3 font-mono text-[12.5px] leading-5";

  if (parsed !== undefined && typeof parsed === "object" && parsed !== null) {
    return (
      <div className={boxClass}>
        <JsonNode value={parsed} depth={0} />
      </div>
    );
  }

  const lines = text.split("\n");
  if (lines.length > textFoldLines || text.length > textFoldChars) {
    const preview =
      lines.length > textPreviewLines
        ? lines.slice(0, textPreviewLines).join("\n")
        : `${text.slice(0, 600)}…`;
    const rest = lines.length > textPreviewLines ? lines.slice(textPreviewLines).join("\n") : text;
    return (
      <div className={boxClass}>
        <pre className="whitespace-pre-wrap break-words">{preview}</pre>
        <details className="mt-2">
          <summary className="cursor-pointer select-none text-muted-foreground text-xs hover:text-foreground">
            {t("agents.run.showMore", { count: lines.length })}
          </summary>
          <pre className="mt-1.5 whitespace-pre-wrap break-words">{rest}</pre>
        </details>
      </div>
    );
  }

  return <pre className={boxClass}>{text}</pre>;
}

function isShortInlineJson(value: unknown): boolean {
  try {
    const encoded = JSON.stringify(value);
    return encoded !== undefined && encoded.length <= jsonInlineMaxChars;
  } catch {
    return false;
  }
}

function JsonNode({ value, depth }: { value: unknown; depth: number }) {
  if (typeof value === "string") {
    const lines = value.split("\n");
    if (value.length > jsonStringFoldChars || lines.length > jsonStringFoldLines) {
      const preview = JSON.stringify(`${lines[0]?.slice(0, 120) ?? ""}…`);
      return (
        <details className="inline-block max-w-full align-top">
          <summary className="cursor-pointer select-none break-words text-muted-foreground hover:text-foreground">
            {preview}
          </summary>
          <div className="mt-1 whitespace-pre-wrap break-words pl-3 text-foreground">{value}</div>
        </details>
      );
    }
    return <span>{JSON.stringify(value)}</span>;
  }

  if (value === null || typeof value !== "object") {
    return <span>{JSON.stringify(value)}</span>;
  }

  if (Array.isArray(value)) {
    if (value.length === 0) return <span>[]</span>;
    if (depth > 0 && isShortInlineJson(value)) {
      return <span>{JSON.stringify(value)}</span>;
    }
    const entries = (
      <div className="pl-4">
        {value.map((item, idx) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: JSON array items have no stable ID.
          <div key={idx}>
            <JsonNode value={item} depth={depth + 1} />
            {idx < value.length - 1 ? "," : ""}
          </div>
        ))}
      </div>
    );
    if (depth > 0 && (value.length > jsonInlineMaxEntries || !isShortInlineJson(value))) {
      return (
        <details className="inline-block max-w-full align-top">
          <summary className="cursor-pointer select-none text-muted-foreground hover:text-foreground">
            [{t("agents.run.jsonItems", { count: value.length })}]
          </summary>
          {entries}
          <span>]</span>
        </details>
      );
    }
    return <span>[{entries}]</span>;
  }

  const pairs = Object.entries(value as Record<string, unknown>);
  if (pairs.length === 0) return <span>{"{}"}</span>;
  if (depth > 0 && isShortInlineJson(value)) {
    return <span>{JSON.stringify(value)}</span>;
  }
  const entries = (
    <div className="pl-4">
      {pairs.map(([k, v], idx) => (
        <div key={k}>
          <span className="text-muted-foreground">{JSON.stringify(k)}:</span>{" "}
          <JsonNode value={v} depth={depth + 1} />
          {idx < pairs.length - 1 ? "," : ""}
        </div>
      ))}
    </div>
  );
  if (depth > 0 && (pairs.length > jsonInlineMaxEntries || !isShortInlineJson(value))) {
    return (
      <details className="inline-block max-w-full align-top">
        <summary className="cursor-pointer select-none text-muted-foreground hover:text-foreground">
          {`{${t("agents.run.jsonKeys", { count: pairs.length })}}`}
        </summary>
        {entries}
        <span>{"}"}</span>
      </details>
    );
  }
  return (
    <span>
      {"{"}
      {entries}
      {"}"}
    </span>
  );
}
