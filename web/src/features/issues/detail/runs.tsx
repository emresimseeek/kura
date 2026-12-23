import { useRuns } from "@/api/agents";
import type { AgentRun, IssueDetail } from "@/api/types";
import { ErrorState } from "@/components/error-state";
import { useMinute } from "@/components/relative-time";
import { ListSkeleton } from "@/components/skeletons";
import { UserAvatar } from "@/components/user-avatar";
import { t } from "@/i18n";
import { formatClockTime, formatSpan } from "@/lib/format";
import { cn } from "@/lib/utils";
import { formatElapsed } from "../duration";
import type { Lookup } from "../lookup";
import { agentStateText } from "../marks";
import { RunUsage } from "./run-usage";

/** The times that agents worked on the issue, newest first. */
export function Runs({ issue, lookup }: { issue: IssueDetail; lookup: Lookup }) {
  const runs = useRuns(issue.id);
  if (runs.isPending) return <ListSkeleton rows={2} />;
  if (runs.isError) {
    return <ErrorState error={runs.error} onRetry={() => void runs.refetch()} className="py-6" />;
  }
  const linked = runs.data.some((run) => run.url);
  return (
    // Its own width counts, not that of the area, where the facts can stand beside it.
    <div className="@container">
      {/* The rows share the columns, so the lengths and results stand below each other. A name keeps
          its room, and the address of a session gives way first. */}
      <ol
        className={cn(
          "grid grid-cols-[minmax(0,1fr)_auto] gap-x-4",
          linked
            ? "@xl:grid-cols-[minmax(8rem,1fr)_repeat(3,auto)_minmax(4rem,1fr)]"
            : "@xl:grid-cols-[minmax(8rem,1fr)_repeat(3,auto)]",
        )}
      >
        {runs.data.map((run) => (
          <RunRow key={run.id} run={run} issue={issue} lookup={lookup} />
        ))}
      </ol>
    </div>
  );
}

function RunRow({ run, issue, lookup }: { run: AgentRun; issue: IssueDetail; lookup: Lookup }) {
  useMinute();
  const agent = lookup.user(run.agent_id);
  const name = agent?.name ?? t("common.agent");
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
