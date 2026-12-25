import { type ReactNode, useId } from "react";
import { useFindUser } from "@/api/members";
import type { Project, UsageReport, UsageShare } from "@/api/types";
import { sumOf, tokensOf, type useProjectUsage, useWorkspaceUsage } from "@/api/usage";
import { ErrorState } from "@/components/error-state";
import { Section } from "@/components/layout";
import { UserAvatar } from "@/components/user-avatar";
import { useKept } from "@/hooks/use-kept";
import { t } from "@/i18n";
import { formatCompact, formatDay, formatNumber } from "@/lib/format";
import { Chart } from "./charts";
import { chartsClass, usageRowClass } from "./skeletons";
import { shortened } from "./usage";

type UsageQuery = Pick<
  ReturnType<typeof useProjectUsage>,
  "data" | "error" | "isFetched" | "refetch"
>;

/**
 * What the agents used in a project. Nothing at all before the first run that reported. The page
 * asks, because it waits for this too: a second one that asks would begin again after a failure.
 */
export function ProjectUsage({ project, usage }: { project: Project; usage: UsageQuery }) {
  const { data } = usage;
  return (
    <Usage usage={usage}>
      {data && (
        <>
          <Weeks weeks={data.weeks} />
          <Shares title={t("planning.usage.models")} shares={data.models} />
          <Agents workspaceId={project.workspace_id} shares={data.agents} />
          <Shares
            title={t("planning.usage.epics")}
            shares={data.epics ?? []}
            nameless={t("planning.usage.noEpic")}
          />
        </>
      )}
    </Usage>
  );
}

/** The same for all projects of a workspace that the person can read. */
export function WorkspaceUsage({ workspaceId }: { workspaceId: string }) {
  const usage = useWorkspaceUsage(workspaceId);
  const { data } = usage;
  return (
    <Usage usage={usage}>
      {data && (
        <>
          <Shares title={t("planning.usage.projects")} shares={data.projects ?? []} />
          <Agents workspaceId={workspaceId} shares={data.agents} />
        </>
      )}
    </Usage>
  );
}

const isAskedAgain = (_: unknown, next: unknown) => next === null;

function Usage({
  usage: { data, error, isFetched, refetch },
  children,
}: {
  usage: UsageQuery;
  children: ReactNode;
}) {
  // It failed. While it is asked again there is no error, and the last one stays until the answer.
  const failure = useKept(error, isAskedAgain);
  if (!data && isFetched) {
    return (
      <Section title={t("planning.usage.title")}>
        <ErrorState error={failure} retrying={!error} onRetry={() => void refetch()} />
      </Section>
    );
  }
  if (!data?.runs) return null;
  const covered = t("planning.usage.runs", { count: data.runs });
  return (
    <Section
      title={t("planning.usage.title")}
      detail={<span className="@max-xl:hidden">{covered}</span>}
      description={<span className="text-xs tabular-nums @xl:hidden">{covered}</span>}
    >
      <div className={chartsClass}>{children}</div>
    </Section>
  );
}

function Weeks({ weeks }: Pick<UsageReport, "weeks">) {
  const cells = (cell: (week: UsageReport["weeks"][number]) => string) => weeks.map(cell);
  const tokens = (value: (week: UsageReport["weeks"][number]) => number) =>
    cells((week) => formatNumber(value(week)));
  return (
    <Chart
      kind="bar"
      running
      level={3}
      title={t("planning.usage.perWeek")}
      labelHeading={t("planning.flow.week")}
      labels={weeks.map(({ start }, index) =>
        index === weeks.length - 1 ? t("planning.flow.thisWeek") : formatDay(start),
      )}
      format={formatNumber}
      axis={formatCompact}
      series={[
        {
          name: t("issues.tokens.counted"),
          tone: "solid",
          values: weeks.map((week) => tokensOf(week)),
        },
      ]}
      more={[
        { name: t("issues.tokens.input"), cells: tokens((week) => week.input) },
        { name: t("issues.tokens.cacheWrite"), cells: tokens((week) => week.cache_write) },
        { name: t("issues.tokens.output"), cells: tokens((week) => week.output) },
        { name: t("issues.tokens.cacheRead"), cells: tokens((week) => week.cache_read) },
        { name: t("planning.usage.runsHeading"), cells: cells(runsOf) },
      ]}
    />
  );
}

const runsOf = ({ runs }: { runs: number }) => t("planning.usage.runs", { count: runs });

function Agents({ workspaceId, shares }: { workspaceId: string; shares: UsageShare[] }) {
  const user = useFindUser(workspaceId);
  return (
    <Shares
      title={t("planning.usage.agents")}
      shares={shares}
      nameless={t("planning.usage.goneAgents")}
      icon={({ id, name }) =>
        id && (
          <UserAvatar
            // Somebody who has left the workspace is not among its people.
            user={user(id) ?? { name, kind: "agent", avatar_file_id: null }}
            size="sm"
            decorative
          />
        )
      }
    />
  );
}

function Shares({
  title,
  shares,
  nameless,
  icon,
}: {
  title: string;
  shares: UsageShare[];
  /** What stands for those that have neither an ID nor a name. */
  nameless?: string;
  icon?: (share: UsageShare) => ReactNode;
}) {
  const id = useId();
  const { rows, others } = shortened(shares);
  const most = Math.max(1, ...rows.map(tokensOf), others ? tokensOf(sumOf(others)) : 0);
  return (
    <Section title={title} level={3}>
      <ul className="@container divide-y border-b">
        {rows.map((share) => (
          <Share
            key={share.id ?? `${id}${share.name}`}
            name={share.name || nameless || ""}
            icon={icon?.(share)}
            tokens={tokensOf(share)}
            most={most}
            runs={runsOf(share)}
          />
        ))}
        {others && (
          // One run can have several models, so the runs of the others do not add up.
          <Share name={t("planning.usage.others")} tokens={tokensOf(sumOf(others))} most={most} />
        )}
      </ul>
    </Section>
  );
}

function Share({
  name,
  icon,
  tokens,
  most,
  runs,
}: {
  name: string;
  icon?: ReactNode;
  tokens: number;
  most: number;
  runs?: string;
}) {
  return (
    <li className={usageRowClass}>
      <span className="flex min-w-0 items-center gap-2">
        {icon}
        <span className="truncate" title={name}>
          {name}
        </span>
      </span>
      <span aria-hidden="true" className="@max-sm:order-1">
        <span
          className="block h-2 min-w-0.5 rounded-full bg-muted-foreground/40"
          style={{ width: `${(tokens / most) * 100}%` }}
        />
      </span>
      <span className="text-right text-muted-foreground text-xs tabular-nums @max-sm:order-1">
        {runs}
      </span>
      <span className="text-right tabular-nums" title={formatNumber(tokens)}>
        {formatCompact(tokens)}
      </span>
    </li>
  );
}
