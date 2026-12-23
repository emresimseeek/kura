import { type ReactNode, useId } from "react";
import { useFindUser } from "@/api/members";
import type { Project, UsageReport, UsageShare } from "@/api/types";
import { sumOf, tokensOf, useProjectUsage, useWorkspaceUsage } from "@/api/usage";
import { ErrorState } from "@/components/error-state";
import { Section } from "@/components/layout";
import { UserAvatar } from "@/components/user-avatar";
import { t } from "@/i18n";
import { formatCompact, formatDay, formatNumber } from "@/lib/format";
import { Chart } from "./charts";
import { chartsClass, usageRowClass } from "./skeletons";
import { shortened } from "./usage";

/** What the agents used in a project. Nothing at all before the first run that reported. */
export function ProjectUsage({ project }: { project: Project }) {
  const usage = useProjectUsage(project.id);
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

function Usage({
  usage: { data, error, refetch },
  children,
}: {
  usage: Pick<ReturnType<typeof useProjectUsage>, "data" | "error" | "refetch">;
  children: ReactNode;
}) {
  if (!data && error) {
    return (
      <Section title={t("planning.usage.title")}>
        <ErrorState error={error} onRetry={() => void refetch()} />
      </Section>
    );
  }
  if (!data?.reported) return null;
  const covered = t("planning.usage.reported", {
    reported: formatNumber(data.reported),
    runs: formatNumber(data.runs),
  });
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
    cells((week) => (isKnown(week) ? formatNumber(value(week)) : t("planning.usage.notKnown")));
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
      missing={t("planning.usage.notKnown")}
      series={[
        {
          name: t("issues.tokens.counted"),
          tone: "solid",
          values: weeks.map((week) => (isKnown(week) ? tokensOf(week) : null)),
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

/** A week without runs used nothing. One whose runs told nothing is another thing. */
const isKnown = ({ runs, reported }: { runs: number; reported: number }) =>
  runs === 0 || reported > 0;

const runsOf = ({ runs, reported }: { runs: number; reported: number }) =>
  reported < runs && reported > 0
    ? t("planning.usage.someRuns", { reported: formatNumber(reported), runs: formatNumber(runs) })
    : t("planning.usage.runs", { count: runs });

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
            tokens={share.reported > 0 ? tokensOf(share) : null}
            most={most}
            runs={runsOf(share)}
          />
        ))}
        {others && (
          // One run can have several models, so the runs of the others do not add up.
          <Share
            name={t("planning.usage.others")}
            tokens={others.some((share) => share.reported > 0) ? tokensOf(sumOf(others)) : null}
            most={most}
          />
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
  /** null is not known, which is not the same as none. */
  tokens: number | null;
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
        {tokens !== null && (
          <span
            className="block h-2 min-w-0.5 rounded-full bg-muted-foreground/40"
            style={{ width: `${(tokens / most) * 100}%` }}
          />
        )}
      </span>
      <span className="text-right text-muted-foreground text-xs tabular-nums @max-sm:order-1">
        {runs}
      </span>
      {tokens === null ? (
        <span className="text-right text-muted-foreground">{t("planning.usage.notKnown")}</span>
      ) : (
        <span className="text-right tabular-nums" title={formatNumber(tokens)}>
          {formatCompact(tokens)}
        </span>
      )}
    </li>
  );
}
