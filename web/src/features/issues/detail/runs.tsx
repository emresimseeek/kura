import { Link } from "@tanstack/react-router";
import { useRuns } from "@/api/agents";
import { canWriteProject } from "@/api/projects";
import { useIssueJobs } from "@/api/runners";
import type { AgentJob, AgentRun, IssueDetail, ProjectDetail } from "@/api/types";
import { ErrorState } from "@/components/error-state";
import { useMinute } from "@/components/relative-time";
import { ListSkeleton } from "@/components/skeletons";
import { UserAvatar } from "@/components/user-avatar";
import {
  jobChoiceText,
  jobStateLabel,
  jobStateTone,
  jobWaitText,
  StatusDot,
} from "@/features/agents/status";
import { WaitCauseAction } from "@/features/agents/wait-cause-actions";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatClockTime, formatCompact, formatSpan } from "@/lib/format";
import { personName } from "@/lib/person";
import { cn } from "@/lib/utils";
import { formatElapsed } from "../duration";
import type { Lookup } from "../lookup";
import { agentStateText } from "../marks";
import { RunUsage } from "./run-usage";

/** The times that agents worked on the issue, newest first. */
export function Runs({
  issue,
  project,
  lookup,
}: {
  issue: IssueDetail;
  project: ProjectDetail;
  lookup: Lookup;
}) {
  const { slug } = useWorkspace();
  const runs = useRuns(issue.id);
  const jobs = useIssueJobs(issue.id);
  const writable = canWriteProject(project);
  if (runs.isPending && jobs.isPending) return <ListSkeleton rows={2} />;
  if (runs.isError && !(jobs.data && jobs.data.length > 0)) {
    return <ErrorState error={runs.error} onRetry={() => void runs.refetch()} className="py-6" />;
  }
  const jobList = jobs.data ?? [];
  const runList = (runs.data ?? []).filter((run) => !run.from_job);
  const linked = runList.some((run) => run.url);
  return (
    // Its own width counts, not that of the area, where the facts can stand beside it.
    <div className="@container grid gap-4">
      {jobList.length > 0 && (
        <ol className="divide-y border-b">
          {jobList.map((job) => (
            <JobRow
              key={job.id}
              job={job}
              slug={slug}
              projectKey={project.key}
              lookup={lookup}
              writable={writable}
            />
          ))}
        </ol>
      )}
      {runList.length > 0 && (
        <ol
          className={cn(
            "grid grid-cols-[minmax(0,1fr)_auto] gap-x-4",
            linked
              ? "@xl:grid-cols-[minmax(8rem,1fr)_repeat(3,auto)_minmax(4rem,1fr)]"
              : "@xl:grid-cols-[minmax(8rem,1fr)_repeat(3,auto)]",
          )}
        >
          {runList.map((run) => (
            <RunRow key={run.id} run={run} issue={issue} lookup={lookup} />
          ))}
        </ol>
      )}
    </div>
  );
}

function JobRow({
  job,
  slug,
  projectKey,
  lookup,
  writable,
}: {
  job: AgentJob;
  slug: string;
  projectKey: string;
  lookup: Lookup;
  writable: boolean;
}) {
  const agent = lookup.user(job.agent_id);
  const start = job.started_at ?? job.created_at;
  const detailText = jobWaitText(job);
  const choiceText = jobChoiceText(job);
  return (
    <li className="flex min-w-0 items-start gap-2.5 py-2 text-sm">
      <StatusDot tone={jobStateTone(job.state, job.runner_away)} className="mt-1.5" />
      <div className="grid min-w-0 flex-1 gap-1">
        <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1">
          <UserAvatar user={agent} size="sm" decorative />
          <span className="min-w-0 flex-1 truncate">
            {agent ? personName(agent) : t("common.agent")}
          </span>
          <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
            {job.ended_at ? formatSpan(start, job.ended_at) : formatClockTime(start)}
          </span>
          {job.tokens_used > 0 && (
            <span className="shrink-0 text-muted-foreground text-xs tabular-nums max-sm:hidden">
              {t("agents.run.tokens", { tokens: formatCompact(job.tokens_used) })}
            </span>
          )}
          <span className="shrink-0 text-xs">{jobStateLabel(job)}</span>
          <WaitCauseAction job={job} slug={slug} projectKey={projectKey} className="text-xs" />
          {writable && (
            <Link
              to="/w/$slug/p/$projectKey/agents"
              params={{ slug, projectKey }}
              search={{
                agent: job.agent_id ?? undefined,
                tab: "runs",
                job: job.id,
              }}
              className="shrink-0 text-xs underline decoration-foreground/30 underline-offset-4 hover:decoration-foreground"
            >
              {t("agents.run.jobLink")}
            </Link>
          )}
        </div>
        {(choiceText || detailText || job.branch) && (
          <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 pl-7 text-muted-foreground text-xs">
            {choiceText && <span>{choiceText}</span>}
            {job.branch && (
              <code className="shrink-0 rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] max-sm:hidden">
                {job.branch}
              </code>
            )}
            {detailText && <span className="break-words">{detailText}</span>}
          </div>
        )}
      </div>
    </li>
  );
}

function RunRow({ run, issue, lookup }: { run: AgentRun; issue: IssueDetail; lookup: Lookup }) {
  useMinute();
  const agent = lookup.user(run.agent_id);
  const name = agent ? personName(agent) : t("common.agent");
  const { started_at: start, ended_at: end } = run;
  const length = formatElapsed(((end ?? Date.now()) - start) / 1000, true);
  const result = () => {
    if (run.result) return t(`issues.runs.result.${run.result}`);
    const state = issue.agent_state;
    return agentStateText(
      state === "quiet" || state === "waiting" ? state : "working",
      issue.open_question,
    );
  };
  return (
    <li className="col-span-full grid min-h-9 grid-cols-subgrid items-center gap-y-0.5 py-1">
      <span
        className="flex min-w-0 items-center gap-2"
        title={[name, run.program].filter(Boolean).join(" · ")}
      >
        <UserAvatar user={agent} size="sm" decorative />
        <span className="truncate">{name}</span>
      </span>
      <span className="col-start-1 row-start-2 pl-7 text-muted-foreground text-xs tabular-nums @xl:col-start-auto @xl:row-start-auto @xl:pl-0 @xl:text-right">
        {end === null
          ? t("issues.runs.untilNow", { time: formatClockTime(start) })
          : formatSpan(start, end)}
        <span className="@xl:hidden">{` · ${length}`}</span>
      </span>
      <span className="hidden text-right text-muted-foreground text-xs tabular-nums @xl:block">
        {length}
      </span>
      <span className="col-start-2 row-start-1 text-right @xl:col-start-auto @xl:row-start-auto @xl:text-left">
        {result()}
      </span>
      {run.url && (
        <a
          href={run.url}
          target="_blank"
          rel="noreferrer"
          title={run.url}
          aria-label={t("issues.runs.session", { host: hostOf(run.url) })}
          className="col-start-2 row-start-2 max-w-40 justify-self-end truncate rounded-sm text-xs underline decoration-foreground/30 underline-offset-4 outline-none hover:decoration-foreground focus-visible:ring-2 focus-visible:ring-ring @xl:col-start-auto @xl:row-start-auto @xl:max-w-[min(100%,10rem)] @xl:text-sm"
        >
          {hostOf(run.url)}
        </a>
      )}
      {run.usage && (
        <RunUsage usage={run.usage} className="col-span-full col-start-1 ml-7 @xl:row-start-2" />
      )}
    </li>
  );
}

function hostOf(url: string): string {
  try {
    return new URL(url).host;
  } catch {
    return url;
  }
}
