import { ChartSpline } from "lucide-react";
import { useState } from "react";
import { useBurndown, useSprints, useVelocity } from "@/api/planning";
import { Choice } from "@/components/choice";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { ScrollArea, Section } from "@/components/layout";
import { TextSkeleton } from "@/components/skeletons";
import { TopBar, useProject } from "@/features/shell";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { Chart } from "../charts";

export default function ReportsRoute() {
  const project = useProject();
  const sprints = useSprints(project.id);
  const velocity = useVelocity(project.id);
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
      className="max-w-36 @xl:max-w-64 @4xl:max-w-36 @6xl:max-w-64"
      options={started.map((item) => ({ value: item.id, label: item.name }))}
    />
  );

  return (
    <>
      <TopBar title={t("common.nav.reports")} />
      <ScrollArea>
        {(sprints.isPending || velocity.isPending) && !error && <TextSkeleton />}
        {error && (
          <ErrorState
            error={error}
            onRetry={() => {
              void sprints.refetch();
              void velocity.refetch();
            }}
          />
        )}
        {sprints.data && started.length === 0 && (
          <EmptyState
            icon={ChartSpline}
            title={t("planning.report.emptyTitle")}
            description={t(
              project.sprints_enabled ? "planning.report.emptyDescription" : "planning.sprint.off",
            )}
          />
        )}
        {sprint && (
          <div className="grid grid-cols-1 items-start gap-8 p-(--gutter) *:[--gutter:0px] @4xl:grid-cols-2">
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
                  <TextSkeleton className="p-0" />
                )}
              </Section>
            )}
            {velocity.data && velocity.data.length > 0 ? (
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
              velocity.data && (
                <Section title={t("planning.report.velocity")}>
                  <p className="text-muted-foreground">{t("planning.report.noVelocity")}</p>
                </Section>
              )
            )}
          </div>
        )}
      </ScrollArea>
    </>
  );
}
