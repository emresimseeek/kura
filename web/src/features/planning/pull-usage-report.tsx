import { TriangleAlert } from "lucide-react";
import { useId, useState } from "react";
import { useAccount } from "@/api/account";
import type { Project, PullUsageModel, PullUsageReport, Tokens } from "@/api/types";
import { useProjectPullUsage } from "@/api/usage";
import { Choice } from "@/components/choice";
import { ErrorState } from "@/components/error-state";
import { Section } from "@/components/layout";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableFooter,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { useKept } from "@/hooks/use-kept";
import { useToday } from "@/hooks/use-today";
import { t } from "@/i18n";
import { formatCompact, formatDay, formatNumber, parseDay, toDay } from "@/lib/format";

type PeriodPreset = "24h" | "7d" | "30d" | "custom";

const dayMs = 24 * 60 * 60 * 1000;
const maxRangeDays = 366;

const tokenColumns = [
  { key: "input", label: "issues.tokens.input" },
  { key: "cache_write", label: "issues.tokens.cacheWrite" },
  { key: "cache_read", label: "issues.tokens.cacheRead" },
  { key: "output", label: "issues.tokens.output" },
] as const satisfies readonly { key: keyof Tokens; label: string }[];

const isAskedAgain = (_: unknown, next: unknown) => next === null;

/** Adds calendar days to a YYYY-MM-DD date string without time-zone drift. */
function addDays(day: string, days: number): string {
  const date = parseDay(day);
  date.setDate(date.getDate() + days);
  return toDay(date);
}

/** Midnight at the start of YYYY-MM-DD in an IANA time zone (UTC ms). */
function dayStartInZone(day: string, timeZone: string): number {
  const [y = 1970, m = 1, d = 1] = day.split("-").map(Number);
  const utcGuess = Date.UTC(y, m - 1, d, 0, 0, 0);
  const offsetAt = (ms: number): number => {
    try {
      const parts = Object.fromEntries(
        new Intl.DateTimeFormat("en-US", {
          timeZone,
          hourCycle: "h23",
          year: "numeric",
          month: "2-digit",
          day: "2-digit",
          hour: "2-digit",
          minute: "2-digit",
          second: "2-digit",
        })
          .formatToParts(ms)
          .map((part) => [part.type, Number(part.value)]),
      );
      return (
        Date.UTC(
          parts.year ?? 1970,
          (parts.month ?? 1) - 1,
          parts.day ?? 1,
          parts.hour ?? 0,
          parts.minute ?? 0,
          parts.second ?? 0,
        ) - ms
      );
    } catch {
      return -new Date(ms).getTimezoneOffset() * 60_000;
    }
  };
  const first = utcGuess - offsetAt(utcGuess);
  return utcGuess - offsetAt(first);
}

function daysBetween(from: string, to: string): number {
  const [fy = 1970, fm = 1, fd = 1] = from.split("-").map(Number);
  const [ty = 1970, tm = 1, td = 1] = to.split("-").map(Number);
  return Math.round((Date.UTC(ty, tm - 1, td) - Date.UTC(fy, fm - 1, fd)) / dayMs);
}

function roundedMinuteNow(): number {
  return Math.ceil(Date.now() / 60_000) * 60_000;
}

/**
 * Per-merged-pull-request token usage for a project and period, split by model and kind of job.
 * Different models are never added together; standalone work stays separate.
 */
export function PullUsage({ project }: { project: Project }) {
  const timeZone = useAccount().time_zone;
  const todayDay = useToday();
  const headingId = useId();
  const fromId = useId();
  const toId = useId();
  const [preset, setPreset] = useState<PeriodPreset>("7d");
  const [anchor, setAnchor] = useState(() => roundedMinuteNow());
  const [fromDay, setFromDay] = useState(() => addDays(todayDay, -6));
  const [toDayValue, setToDayValue] = useState(todayDay);

  const customInvalid =
    preset === "custom" && (fromDay === "" || toDayValue === "" || fromDay > toDayValue);
  const customTooLong =
    preset === "custom" && !customInvalid && daysBetween(fromDay, toDayValue) + 1 > maxRangeDays;

  const range: { since?: number; until?: number } = (() => {
    if (preset === "24h") return { since: anchor - dayMs, until: anchor };
    if (preset === "30d") return { since: anchor - 30 * dayMs, until: anchor };
    if (preset === "custom" && !customInvalid && !customTooLong) {
      return {
        since: dayStartInZone(fromDay, timeZone),
        until: dayStartInZone(addDays(toDayValue, 1), timeZone),
      };
    }
    return {};
  })();

  const enabled = !customInvalid && !customTooLong;
  const usage = useProjectPullUsage(project.id, range, enabled);
  const { data, error, isPending, isFetched, refetch } = usage;
  const failure = useKept(error, isAskedAgain);

  const onPresetChange = (next: PeriodPreset) => {
    setPreset(next);
    if (next === "24h" || next === "30d") {
      setAnchor(roundedMinuteNow());
    }
  };

  const periodControl = (
    <Choice
      label={t("planning.pullUsage.period")}
      value={preset}
      onChange={onPresetChange}
      className="w-40 shrink-0"
      options={[
        { value: "24h", label: t("planning.pullUsage.last24h") },
        { value: "7d", label: t("planning.pullUsage.last7d") },
        { value: "30d", label: t("planning.pullUsage.last30d") },
        { value: "custom", label: t("planning.pullUsage.custom") },
      ]}
    />
  );

  return (
    <section aria-labelledby={headingId} className="grid min-w-0 grid-cols-1 gap-2">
      <div className="flex min-h-8 flex-wrap items-center justify-between gap-x-4 gap-y-2">
        <h2 id={headingId} className="min-w-0 font-medium">
          {t("planning.pullUsage.title")}
        </h2>
        {periodControl}
      </div>
      <div className="grid min-w-0 gap-6">
        {preset === "custom" && (
          <div className="grid gap-2">
            <div className="flex flex-wrap items-end gap-3">
              <div className="grid min-w-36 flex-1 gap-1.5 sm:flex-none">
                <Label htmlFor={fromId}>{t("planning.pullUsage.from")}</Label>
                <Input
                  id={fromId}
                  type="date"
                  value={fromDay}
                  max={toDayValue || undefined}
                  onChange={(event) => setFromDay(event.target.value)}
                />
              </div>
              <div className="grid min-w-36 flex-1 gap-1.5 sm:flex-none">
                <Label htmlFor={toId}>{t("planning.pullUsage.to")}</Label>
                <Input
                  id={toId}
                  type="date"
                  value={toDayValue}
                  min={fromDay || undefined}
                  onChange={(event) => setToDayValue(event.target.value)}
                />
              </div>
            </div>
            {customInvalid && (
              <p role="alert" className="text-destructive text-xs">
                {t("planning.pullUsage.invalidRange")}
              </p>
            )}
            {customTooLong && (
              <p role="alert" className="text-destructive text-xs">
                {t("planning.pullUsage.rangeTooLong")}
              </p>
            )}
          </div>
        )}

        {enabled && !data && isPending && <Skeleton className="h-32 w-full rounded-lg" />}
        {enabled && !data && isFetched && (
          <ErrorState error={failure} retrying={!error} onRetry={() => void refetch()} />
        )}
        {enabled && data && <ReportBody data={data} />}
      </div>
    </section>
  );
}

function ReportBody({ data }: { data: PullUsageReport }) {
  const validDate = formatDay(data.valid_from, 0);
  const hasOther = [data.pulls, data.standalone, data.other_issues].some((group) =>
    group.some((model) => model.kinds.some((row) => row.kind === "other")),
  );
  return (
    <div className="grid min-w-0 gap-8">
      <div className="grid gap-1.5 tabular-nums">
        <p className="text-sm">
          {data.merged_pulls > 0
            ? t("planning.pullUsage.merged", { count: data.merged_pulls })
            : t("planning.pullUsage.empty")}
        </p>
        {data.older_jobs > 0 ? (
          <p className="flex items-start gap-1.5 text-foreground text-xs">
            <TriangleAlert
              aria-hidden="true"
              className="mt-0.5 size-3.5 shrink-0 text-(--tag-amber)"
            />
            <span>
              {t("planning.pullUsage.olderJobs", {
                count: data.older_jobs,
                date: validDate,
                version: data.valid_from_version,
              })}
            </span>
          </p>
        ) : (
          <p className="text-muted-foreground text-xs">
            {t("planning.pullUsage.validFrom", {
              version: data.valid_from_version,
              date: validDate,
            })}
          </p>
        )}
        {data.merged_pulls > 0 && (
          <p className="text-muted-foreground text-xs">{t("planning.pullUsage.perPullNote")}</p>
        )}
        {hasOther && (
          <p className="text-muted-foreground text-xs">{t("planning.pullUsage.otherNote")}</p>
        )}
      </div>

      {data.pulls.length > 0 && (
        <div className="grid min-w-0 gap-6">
          {data.pulls.map((model) => (
            <ModelTable key={model.model} model={model} perPull />
          ))}
        </div>
      )}

      {data.standalone.length > 0 && (
        <Section
          level={3}
          title={t("planning.pullUsage.standalone")}
          description={t("planning.pullUsage.standaloneHint")}
        >
          <div className="grid min-w-0 gap-6">
            {data.standalone.map((model) => (
              <ModelTable key={model.model} model={model} perPull={false} />
            ))}
          </div>
        </Section>
      )}

      {data.other_issues.length > 0 && (
        <Section
          level={3}
          title={t("planning.pullUsage.otherIssues")}
          description={t("planning.pullUsage.otherIssuesHint")}
        >
          <div className="grid min-w-0 gap-6">
            {data.other_issues.map((model) => (
              <ModelTable key={model.model} model={model} perPull={false} />
            ))}
          </div>
        </Section>
      )}
    </div>
  );
}

function ModelTable({ model, perPull }: { model: PullUsageModel; perPull: boolean }) {
  const name = model.model || t("planning.pullUsage.unknownModel");
  const showPerPull = perPull && model.per_pull !== undefined;
  const totalJobs = showPerPull && model.per_pull ? model.per_pull.jobs : model.jobs;

  const cellValue = (totals: Tokens, avg: Tokens | undefined, key: keyof Tokens) => {
    const shown = showPerPull && avg ? avg[key] : totals[key];
    const title =
      showPerPull && avg
        ? t("planning.pullUsage.perPullTotalTooltip", {
            perPull: formatNumber(avg[key]),
            total: formatNumber(totals[key]),
          })
        : formatNumber(totals[key]);
    return (
      <TableCell key={key} title={title} className="text-right tabular-nums">
        {formatCompact(shown)}
      </TableCell>
    );
  };

  return (
    <div className="grid min-w-0 gap-2">
      <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
        <h4 className="min-w-0 truncate font-medium text-sm" title={name}>
          {name}
        </h4>
        <span
          className="shrink-0 text-muted-foreground text-xs tabular-nums"
          title={
            showPerPull ? t("planning.pullUsage.jobsTooltip", { total: model.jobs }) : undefined
          }
        >
          {showPerPull
            ? t("planning.pullUsage.jobsPerPull", {
                count: totalJobs,
                jobs: formatNumber(totalJobs),
              })
            : t("planning.pullUsage.jobs", { count: model.jobs })}
        </span>
      </div>
      <Table className="md:table-fixed" boxClassName="max-md:pb-2">
        <colgroup>
          <col className="md:w-[28%]" />
          <col className="md:w-[10%]" />
          <col className="md:w-[14%]" />
          <col className="md:w-[18%]" />
          <col className="md:w-[18%]" />
          <col className="md:w-[12%]" />
        </colgroup>
        <TableHeader>
          <TableRow>
            <TableHead scope="col">{t("planning.pullUsage.kindHeading")}</TableHead>
            <TableHead scope="col" className="text-right">
              {t("planning.pullUsage.jobsHeading")}
            </TableHead>
            {tokenColumns.map((col) => (
              <TableHead key={col.key} scope="col" className="text-right">
                {t(col.label)}
              </TableHead>
            ))}
          </TableRow>
        </TableHeader>
        <TableBody>
          {model.kinds.map((row) => {
            const shownJobs = showPerPull && row.per_pull ? row.per_pull.jobs : row.jobs;
            return (
              <TableRow key={row.kind}>
                <TableCell className="whitespace-nowrap">
                  {t(`planning.pullUsage.kind.${row.kind}`)}
                </TableCell>
                <TableCell
                  title={
                    showPerPull
                      ? t("planning.pullUsage.jobsTooltip", { total: row.jobs })
                      : undefined
                  }
                  className="text-right tabular-nums"
                >
                  {formatNumber(shownJobs)}
                </TableCell>
                {tokenColumns.map((col) => cellValue(row, row.per_pull, col.key))}
              </TableRow>
            );
          })}
        </TableBody>
        <TableFooter>
          <TableRow>
            <TableCell className="whitespace-nowrap">
              {t("planning.pullUsage.totalForModel", { model: name })}
            </TableCell>
            <TableCell
              title={
                showPerPull ? t("planning.pullUsage.jobsTooltip", { total: model.jobs }) : undefined
              }
              className="text-right tabular-nums"
            >
              {formatNumber(totalJobs)}
            </TableCell>
            {tokenColumns.map((col) => cellValue(model, model.per_pull, col.key))}
          </TableRow>
        </TableFooter>
      </Table>
    </div>
  );
}
