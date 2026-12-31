import { ChartSpline } from "lucide-react";
import { useState } from "react";
import { useFlow } from "@/api/flow";
import { useBurndown, useSprints, useVelocity } from "@/api/planning";
import { useProjectUsage } from "@/api/usage";
import { Choice } from "@/components/choice";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { ScrollArea, Section } from "@/components/layout";
import { TopBar, useProject } from "@/features/shell";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { Chart } from "../charts";
import { FlowReport } from "../flow-report";
import { PullUsage } from "../pull-usage-report";
import {
  ChartAreaSkeleton,
  chartsClass,
  ReportsSkeleton,
  reportsClass,
  SprintReportsSkeleton,
  sprintChoiceClass,
} from "../skeletons";
import { ProjectUsage } from "../usage-report";

export default function ReportsRoute() {
  const project = useProject();
  const flow = useFlow(project.id);
  const usage = useProjectUsage(project.id);
  const { data } = flow;
  // Only the first answer, also when it is an error. Asked again, it waits in its own part.
  const waits = usage.isPending && !usage.isFetched;
  // With sprints there is a second part, which says itself what it waits for.
  const empty =
    data?.finished === 0 &&
    data.weeks.every((week) => week.created === 0) &&
    !project.sprints_enabled;

  return (
    <>
      <TopBar title={t("common.nav.reports")} />
      <ScrollArea>
        {/* What agents used stands between the others, so it comes with them. */}
        {(flow.isPending || (waits && !empty)) && <ReportsSkeleton />}
        {flow.isError && !data && (
          <ErrorState error={flow.error} onRetry={() => void flow.refetch()} />
        )}
        {empty && (
          <EmptyState
            icon={ChartSpline}
            title={t("planning.report.emptyTitle")}
            description={t("planning.flow.emptyDescription")}
          />
        )}
        {data && !empty && !waits && (
          <div className={reportsClass}>
            <FlowReport flow={data} project={project} />
            <ProjectUsage project={project} usage={usage} />
            <PullUsage project={project} />
            {project.sprints_enabled && <SprintReports projectId={project.id} />}
          </div>
        )}
      </ScrollArea>
    </>
  );
}

/** Burndown and velocity. */
function SprintReports({ projectId }: { projectId: string }) {
  const sprints = useSprints(projectId);
  const velocity = useVelocity(projectId);
  const [chosen, setChosen] = useState<string>();
  // The active sprint first, then the newest closed one.
  const started = [...(sprints.data ?? [])]
    .filter((sprint) => sprint.state !== "planned")
    .sort((a, b) => (b.started_at ?? 0) - (a.started_at ?? 0));
  const sprint = started.find((item) => item.id === chosen) ?? started[0];
  const burndown = useBurndown(sprint?.id);
  const error = sprints.error ?? velocity.error;
  const choice = sprint && (
    <Choice
      label={t("planning.report.sprint")}
      value={sprint.id}
      onChange={setChosen}
      // Leaves room for the title and the button beside it, one or two charts in a line.
      className={sprintChoiceClass}
      options={started.map((item) => ({ value: item.id, label: item.name }))}
    />
  );

  if (error) {
    return (
      <ErrorState
        error={error}
        onRetry={() => {
          void sprints.refetch();
          void velocity.refetch();
        }}
      />
    );
  }
  if (!sprints.data || !velocity.data) return <SprintReportsSkeleton />;
  if (!sprint) {
    return (
      <Section title={t("planning.report.burndown")}>
        <p className="text-muted-foreground">{t("planning.report.emptyDescription")}</p>
      </Section>
    );
  }
  return (
    <div className={chartsClass}>
      {burndown.data ? (
        <Chart
          key={sprint.id}
          kind="line"
          title={t("planning.report.burndown")}
          controls={choice}
          note={t(
            burndown.data.unit === "points"
              ? "planning.report.totalPoints"
              : "planning.report.totalIssues",
            { total: burndown.data.total },
          )}
          labelHeading={t("planning.report.day")}
          labels={burndown.data.days.map((day) => formatDay(day.date))}
          series={[
            {
              name: t("planning.report.remaining"),
              tone: "solid",
              values: burndown.data.days.map((day) => day.remaining),
            },
            {
              name: t("planning.report.ideal"),
              tone: "quiet",
              values: burndown.data.days.map((day) => day.ideal),
            },
          ]}
        />
      ) : (
        <Section title={t("planning.report.burndown")} actions={choice}>
          {burndown.isError ? (
            <ErrorState error={burndown.error} onRetry={() => void burndown.refetch()} />
          ) : (
            <ChartAreaSkeleton />
          )}
        </Section>
      )}
      {velocity.data.length > 0 ? (
        <Chart
          kind="bar"
          title={t("planning.report.velocity")}
          labelHeading={t("planning.report.sprint")}
          labels={velocity.data.map((entry) => entry.name)}
          series={[
            {
              name: t("planning.report.committed"),
              tone: "quiet",
              values: velocity.data.map((entry) => entry.committed),
            },
            {
              name: t("planning.report.completed"),
              tone: "solid",
              values: velocity.data.map((entry) => entry.completed),
            },
          ]}
        />
      ) : (
        <Section title={t("planning.report.velocity")}>
          <p className="text-muted-foreground">{t("planning.report.noVelocity")}</p>
        </Section>
      )}
    </div>
  );
}
