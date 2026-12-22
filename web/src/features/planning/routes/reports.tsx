import { ChartSpline } from "lucide-react";
import { useState } from "react";
import { useBurndown, useSprints, useVelocity } from "@/api/planning";
import { Choice } from "@/components/choice";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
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

  return (
    <>
      <TopBar title={t("common.nav.reports")} />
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
        <div className="grid grid-cols-1 gap-8 px-(--gutter) py-6 *:[--gutter:0px]">
          <section className="grid min-w-0 grid-cols-1 gap-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h2 className="font-medium">{t("planning.report.burndown")}</h2>
              <Choice
                label={t("planning.report.sprint")}
                value={sprint.id}
                onChange={setChosen}
                options={started.map((item) => ({ value: item.id, label: item.name }))}
              />
            </div>
            {burndown.isPending && <TextSkeleton />}
            {burndown.isError && (
              <ErrorState error={burndown.error} onRetry={() => void burndown.refetch()} />
            )}
            {burndown.data && (
              <>
                <p className="text-muted-foreground text-xs tabular-nums">
                  {burndown.data.unit === "points"
                    ? t("planning.report.totalPoints", { total: burndown.data.total })
                    : t("planning.report.totalIssues", { total: burndown.data.total })}
                </p>
                <Chart
                  key={sprint.id}
                  kind="line"
                  title={t("planning.report.burndown")}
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
              </>
            )}
          </section>
          <section className="grid min-w-0 grid-cols-1 gap-3">
            <h2 className="font-medium">{t("planning.report.velocity")}</h2>
            {velocity.data?.length === 0 && (
              <p className="text-muted-foreground">{t("planning.report.noVelocity")}</p>
            )}
            {velocity.data && velocity.data.length > 0 && (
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
            )}
          </section>
        </div>
      )}
    </>
  );
}
