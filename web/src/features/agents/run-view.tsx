import { Link } from "@tanstack/react-router";
import { useVirtualizer } from "@tanstack/react-virtual";
import { Check, Copy, FileText, MessageSquare, Pencil, Search, Terminal, X } from "lucide-react";
import { useMemo, useRef, useState } from "react";
import {
  useAgentJobs,
  useJob,
  useJobSteps,
  useMessageJob,
  useOrderProjectBuilds,
  useProjectBuilds,
  useProjectJobs,
  useRetryJob,
  useStopJob,
  useTalkJobs,
} from "@/api/runners";
import type { AgentBuild, AgentJob, AgentJobState, Issue, JobStep, TeamNode } from "@/api/types";
import { Choice } from "@/components/choice";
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
import {
  buildTimelineSegments,
  formatOffset,
  formatStepDuration,
  parseDiffStat,
  splitStepTitle,
} from "./logic";
import { jobReasonLabel, jobStateLabel, jobStateTone, jobWaitText, StatusDot } from "./status";
import { AllowPathDialog, ChooseRepoDialog, FreshRetryDialog } from "./wait-cause-actions";

interface RunViewProps {
  workspaceId: string;
  slug: string;
  projectId: string;
  node: TeamNode;
  selectedJobId?: string;
  onSelectJob: (jobId: string) => void;
  issues: readonly Issue[];
  talkJob: AgentJob | null;
  canWrite: boolean;
  canManage: boolean;
}

const virtualizeThreshold = 200;

/** Run screen matching D-run-dark.png / D-run-light.png with live steps and virtualization. */
export function RunView({
  workspaceId,
  slug,
  projectId,
  node,
  selectedJobId,
  onSelectJob,
  issues,
  talkJob,
  canWrite,
  canManage,
}: RunViewProps) {
  useMinute();
  const talkJobs = useTalkJobs(projectId, node.agent_id);
  const explicitJob = useJob(selectedJobId);
  const buildsQuery = useProjectBuilds(projectId);
  const orderBuilds = useOrderProjectBuilds(projectId);
  const stop = useStopJob();
  const retry = useRetryJob();
  const sendMsg = useMessageJob();
  const [draft, setDraft] = useState("");
  const [selectedSeq, setSelectedSeq] = useState<number | null>(null);
  const [detailOpen, setDetailOpen] = useState(false);
  const [freshOpen, setFreshOpen] = useState(false);
  const [allowPathOpen, setAllowPathOpen] = useState(false);
  const [chooseRepoOpen, setChooseRepoOpen] = useState(false);
  const [jobsScope, setJobsScope] = useState<"agent" | "project">("agent");
  const [jobsState, setJobsState] = useState<string>("");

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

  const stepsQuery = useJobSteps(activeJob?.id, Boolean(activeJob));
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

  const selectedStep = useMemo(() => {
    if (selectedSeq !== null) return steps.find((item) => item.seq === selectedSeq) ?? null;
    // Match D-run drawing: pick the newest error by default on desktop when one exists.
    return [...steps].reverse().find((item) => item.kind === "error") ?? null;
  }, [selectedSeq, steps]);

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
  const canStop =
    canWrite &&
    (activeJob.state === "running" ||
      activeJob.state === "queued" ||
      activeJob.state === "waiting");
  const canRetry =
    canWrite &&
    (activeJob.state === "waiting" ||
      activeJob.state === "failed" ||
      activeJob.state === "stopped" ||
      activeJob.state === "canceled");
  const canFreshRetry = canRetry && Boolean(activeJob.issue_id);
  const waitText = jobWaitText(activeJob);

  const handleSend = async () => {
    const body = draft.trim();
    if (!body) return;
    await sendMsg.mutateAsync({ id: activeJob.id, body });
    setDraft("");
  };

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {/* Header + timeline */}
      <div className="shrink-0 px-6 pt-3.5 max-md:px-4">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
          <h1 className="min-w-0 flex-1 truncate font-semibold text-lg leading-[26px]">
            {linkedIssue?.title ?? waitText ?? t("agents.run.titleFallback")}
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
                pending={retry.isPending}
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
                pending={retry.isPending}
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
          {activeJob.tokens_used > 0 && (
            <span className="tabular-nums">
              {t("agents.run.tokens", { tokens: formatCompact(activeJob.tokens_used) })}
            </span>
          )}
          {steps.length > virtualizeThreshold && (
            <span className="tabular-nums">
              {t("agents.run.virtualized", { count: steps.length })}
            </span>
          )}
        </div>

        {activeJob.runner_away && (
          <p className="mt-1.5 text-[var(--tag-amber)] text-[13px]">{t("agents.run.runnerAway")}</p>
        )}
        {!activeJob.runner_away && activeJob.wait_cause && waitText && (
          <p className="mt-1.5 text-[var(--tag-amber)] text-[13px]">{waitText}</p>
        )}

        <fieldset
          aria-label={t("agents.run.timelineLabel")}
          className="mt-4 mb-1.5 flex h-3.5 min-w-0 gap-0.5 border-0 p-0"
        >
          {segments.length === 0 ? (
            <span className="h-full flex-1 rounded-[3px] bg-[color-mix(in_oklab,var(--foreground)_10%,transparent)]" />
          ) : (
            segments.map((seg) => (
              <button
                key={seg.seq}
                type="button"
                title={seg.title}
                onClick={() => {
                  setSelectedSeq(seg.seq);
                  setDetailOpen(true);
                }}
                style={{ flex: seg.weight }}
                className={cn(
                  "h-full rounded-[3px] transition-opacity hover:opacity-80",
                  seg.tone === "text" &&
                    "bg-[color-mix(in_oklab,var(--foreground)_16%,transparent)]",
                  seg.tone === "tool" &&
                    "bg-[color-mix(in_oklab,var(--foreground)_46%,transparent)]",
                  seg.tone === "error" && "bg-[var(--tag-red)]",
                  seg.tone === "active" && "bg-[var(--tag-green)]",
                )}
              />
            ))
          )}
        </fieldset>
        <div className="flex justify-between text-muted-foreground text-xs tabular-nums">
          <span>{formatClockTime(startAt)}</span>
          <span className="max-sm:hidden">{formatClockTime(midAt)}</span>
          <span>
            {activeJob.ended_at ? formatClockTime(activeJob.ended_at) : t("agents.run.now")}
          </span>
        </div>
        {visibleBuilds.length > 0 && (
          <div className="mt-3">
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
      <div className="mt-3.5 flex min-h-0 flex-1 overflow-hidden border-t">
        <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
          {stepsQuery.isError ? (
            <ErrorState
              error={stepsQuery.error}
              onRetry={() => void stepsQuery.refetch()}
              className="py-8"
            />
          ) : steps.length === 0 ? (
            <p className="px-6 py-8 text-muted-foreground text-sm">
              {stepsQuery.isPending ? t("common.loading") : t("agents.empty.steps")}
            </p>
          ) : steps.length > virtualizeThreshold ? (
            <VirtualizedStepList
              steps={steps}
              startedAt={startAt}
              selectedSeq={selectedStep?.seq ?? null}
              onSelect={(seq) => {
                setSelectedSeq(seq);
                setDetailOpen(true);
              }}
            />
          ) : (
            <ScrollArea>
              <div className="px-2.5 py-2 max-md:px-1">
                {steps.map((step) => (
                  <StepRow
                    key={`${step.seq}-${step.attempt}`}
                    step={step}
                    startedAt={startAt}
                    selected={selectedStep?.seq === step.seq}
                    onSelect={() => {
                      setSelectedSeq(step.seq);
                      setDetailOpen(true);
                    }}
                  />
                ))}
              </div>
            </ScrollArea>
          )}
        </div>

        {selectedStep && (
          <aside className="w-[372px] shrink-0 overflow-y-auto border-l px-5 py-3.5 max-lg:hidden">
            <StepDetail
              step={selectedStep}
              onClose={() => {
                setSelectedSeq(null);
                setDetailOpen(false);
              }}
            />
          </aside>
        )}
      </div>

      {/* Live message composer */}
      <div className="shrink-0 px-6 pt-4 pb-6 max-md:px-4 max-md:pb-5">
        <AgentComposer
          workspaceId={workspaceId}
          compact
          placeholder={t("agents.composer.placeholderWorking", { name: node.role })}
          value={draft}
          onChange={setDraft}
          onSend={handleSend}
          pending={sendMsg.isPending}
          disabled={!canWrite}
          error={sendMsg.error}
        />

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
                          {iss?.title ?? jobWaitText(job) ?? t("agents.run.titleFallback")}
                        </span>
                        <span className="shrink-0 text-muted-foreground">
                          {t(`agents.state.${job.state}`)}
                        </span>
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
      <Sheet open={detailOpen && selectedStep !== null} onOpenChange={setDetailOpen}>
        <SheetContent
          side="right"
          showCloseButton={false}
          className="w-[min(372px,92vw)] p-5 lg:hidden"
        >
          <SheetHeader className="sr-only">
            <SheetTitle>{t("agents.run.detail")}</SheetTitle>
            <SheetDescription>{selectedStep?.title}</SheetDescription>
          </SheetHeader>
          {selectedStep && <StepDetail step={selectedStep} onClose={() => setDetailOpen(false)} />}
        </SheetContent>
      </Sheet>
    </div>
  );
}

function VirtualizedStepList({
  steps,
  startedAt,
  selectedSeq,
  onSelect,
}: {
  steps: readonly JobStep[];
  startedAt: number;
  selectedSeq: number | null;
  onSelect: (seq: number) => void;
}) {
  const scrollRef = useRef<HTMLDivElement>(null);
  const virtualizer = useVirtualizer({
    count: steps.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => 36,
    getItemKey: (index) => steps[index]?.seq ?? index,
    overscan: 12,
  });

  return (
    <div ref={scrollRef} className="h-full overflow-y-auto px-2.5 py-2 max-md:px-1">
      <div className="relative w-full" style={{ height: virtualizer.getTotalSize() }}>
        {virtualizer.getVirtualItems().map((item) => {
          const step = steps[item.index];
          if (!step) return null;
          return (
            <div
              key={item.key}
              data-index={item.index}
              ref={virtualizer.measureElement}
              className="absolute top-0 left-0 w-full"
              style={{ transform: `translateY(${item.start}px)` }}
            >
              <StepRow
                step={step}
                startedAt={startedAt}
                selected={selectedSeq === step.seq}
                onSelect={() => onSelect(step.seq)}
              />
            </div>
          );
        })}
      </div>
    </div>
  );
}

function stepIcon(step: JobStep) {
  if (step.kind === "error") return X;
  if (step.kind === "message") return MessageSquare;
  if (step.kind === "tool") {
    if (/search|grep|rg|find/i.test(step.title)) return Search;
    if (/edit|change|write|patch/i.test(step.title)) return Pencil;
    if (/run|test|pnpm|go |npm|build/i.test(step.title)) return Terminal;
    return FileText;
  }
  return null;
}

function StepRow({
  step,
  startedAt,
  selected,
  onSelect,
}: {
  step: JobStep;
  startedAt: number;
  selected: boolean;
  onSelect: () => void;
}) {
  const Icon = stepIcon(step);
  const diff = parseDiffStat(`${step.title} ${step.body}`);
  const rightMeta = diff ? `+${diff.added} −${diff.removed}` : formatStepDuration(step.ms);
  const offset = formatOffset(step.at - startedAt);
  const isText = step.kind === "text" || step.kind === "result" || step.kind === "status";
  const cleanedTitle = diff ? step.title.replace(/\s+\+\d+\s+[-−]\d+$/, "") : step.title;
  const { verb, target } = splitStepTitle(cleanedTitle);

  return (
    <button
      type="button"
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
                step.kind === "error" ? "text-[var(--tag-red)]" : "text-muted-foreground",
              )}
            />
          )}
          <span
            className={cn(
              "min-w-0 flex-1 truncate text-sm leading-5",
              step.kind === "error" && "text-[var(--tag-red)]",
            )}
          >
            <span className="font-medium">{verb}</span>
            {target && (
              <>
                {" "}
                <span className={step.kind === "error" ? undefined : "text-muted-foreground"}>
                  {target}
                </span>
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

function StepDetail({ step, onClose }: { step: JobStep; onClose: () => void }) {
  const [copied, setCopied] = useState(false);
  const copyValue = [step.title, step.body].filter(Boolean).join("\n\n");
  const copy = async () => {
    setCopied(await copyText(copyValue));
  };

  return (
    <div className="grid gap-2.5">
      <div className="flex items-center gap-1">
        <h2 className="min-w-0 flex-1 truncate font-semibold text-sm">
          {step.title || t(`agents.run.detail`)}
        </h2>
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
        {step.ms > 0 ? `, ${formatStepDuration(step.ms)}` : ""}
      </p>
      {step.title && !step.body && (
        <pre className="whitespace-pre-wrap break-words rounded-[10px] bg-[color-mix(in_oklab,var(--muted)_45%,var(--background))] px-3.5 py-3 font-mono text-[12.5px] leading-5">
          {step.title}
        </pre>
      )}
      {step.body && (
        <pre className="whitespace-pre-wrap break-words rounded-[10px] bg-[color-mix(in_oklab,var(--muted)_45%,var(--background))] px-3.5 py-3 font-mono text-[12.5px] leading-5">
          {step.body}
        </pre>
      )}
    </div>
  );
}
