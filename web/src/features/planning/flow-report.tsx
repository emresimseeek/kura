import { CircleOff } from "lucide-react";
import type { Flow, FlowStatus, Project } from "@/api/types";
import { StatusIcon } from "@/components/issue-icons";
import { Section } from "@/components/layout";
import { formatElapsed } from "@/features/issues/duration";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { Chart } from "./charts";
import { flowWeeks, unitOf } from "./flow";
import {
  chartsClass,
  waitBarClass,
  waitCountClass,
  waitRowClass,
  waitTimeClass,
} from "./skeletons";

const unitText = {
  days: "planning.flow.inDays",
  hours: "planning.flow.inHours",
  minutes: "planning.flow.inMinutes",
} as const;

/** How much a project finishes, how long that takes and where it waits. Never who does it. */
export function FlowReport({ flow, project }: { flow: Flow; project: Project }) {
  const { weeks } = flow;
  const labels = weeks.map((week) =>
    week.is_open ? t("planning.flow.thisWeek") : formatDay(week.start),
  );
  const unit = unitOf(weeks.map((week) => week.seconds));
  const longest = Math.max(1, ...flow.statuses.map((status) => status.seconds));
  return (
    <>
      <Facts flow={flow} />
      <div className={chartsClass}>
        <Chart
          kind="bar"
          running
          title={t("planning.flow.perWeek")}
          labelHeading={t("planning.flow.week")}
          labels={labels}
          series={[
            {
              name: t("planning.flow.finishedLabel"),
              tone: "solid",
              values: weeks.map((week) => week.finished),
            },
            {
              name: t("planning.flow.createdLabel"),
              tone: "quiet",
              values: weeks.map((week) => week.created),
            },
          ]}
        />
        {weeks.some((week) => week.seconds !== null) ? (
          <Chart
            kind="line"
            running
            title={t("planning.flow.usualPerWeek")}
            labelHeading={t("planning.flow.week")}
            labels={labels}
            note={t(unitText[unit.name])}
            format={(value) => formatElapsed(value * unit.seconds)}
            series={[
              {
                name: t("planning.flow.timeLabel"),
                tone: "solid",
                values: weeks.map(({ seconds }) => seconds && seconds / unit.seconds),
              },
            ]}
          />
        ) : (
          <Section title={t("planning.flow.usualPerWeek")}>
            <p className="text-muted-foreground">{t("planning.flow.tooFewPerWeek")}</p>
          </Section>
        )}
      </div>
      <Section title={t("planning.flow.waits")}>
        {flow.statuses.length === 0 ? (
          <p className="text-muted-foreground">{t("planning.flow.tooFewWait")}</p>
        ) : (
          <ul className="divide-y border-b">
            {flow.statuses.map((status) => (
              <Wait key={status.id} status={status} longest={longest} project={project} />
            ))}
          </ul>
        )}
      </Section>
    </>
  );
}

function Facts({ flow }: { flow: Flow }) {
  const { finished, seconds, due, unknown } = flow;
  const whole = flow.weeks.length === flowWeeks;
  return (
    <div className="grid gap-1 tabular-nums">
      <p>
        {[
          whole
            ? t("planning.flow.finished", { count: finished })
            : t("planning.flow.finishedSince", { count: finished, date: formatDay(flow.from) }),
          seconds === null
            ? t("planning.flow.tooFew")
            : t("planning.flow.usual", { time: formatElapsed(seconds) }),
          due.total > 0 && t("planning.flow.due", due),
        ]
          .filter(Boolean)
          .join(" ")}
      </p>
      {unknown > 0 && (
        <p className="text-muted-foreground">{t("planning.flow.unknown", { count: unknown })}</p>
      )}
    </div>
  );
}

function Wait({
  status: { id, name, seconds, issues },
  longest,
  project,
}: {
  status: FlowStatus;
  longest: number;
  project: Project;
}) {
  const status = project.statuses.find((other) => other.id === id);
  return (
    <li className={waitRowClass}>
      <span className="flex min-w-0 items-center gap-2">
        {status ? (
          <StatusIcon status={status} decorative />
        ) : (
          <CircleOff aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
        )}
        <span className="truncate">{id === null ? t("planning.flow.deleted") : name}</span>
      </span>
      <span aria-hidden="true" className={waitBarClass}>
        <span
          className="block h-2 min-w-0.5 rounded-full bg-muted-foreground/40"
          style={{ width: `${(seconds / longest) * 100}%` }}
        />
      </span>
      <span className={waitCountClass}>{t("planning.flow.issues", { count: issues })}</span>
      <span className={waitTimeClass}>{formatElapsed(seconds)}</span>
    </li>
  );
}
