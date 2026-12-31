import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  AlertCircle,
  AlertTriangle,
  ArrowUpRight,
  CheckCircle2,
  Clock,
  MinusCircle,
} from "lucide-react";
import { use, useMemo, useState } from "react";
import { useAutomationRuns } from "@/api/automations";
import { peopleQuery } from "@/api/members";
import type { Automation, AutomationRun, AutomationRunState, CustomField } from "@/api/types";
import { ErrorState } from "@/components/error-state";
import { RelativeTime } from "@/components/relative-time";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { openIssue } from "@/features/issues";
import { useOptionalProject, WorkspaceContext } from "@/features/shell/scope";
import { t, translateDetail } from "@/i18n";
import { formatDateTime, formatDateTimeInZone } from "@/lib/format";
import { personName } from "@/lib/person";
import { cn } from "@/lib/utils";

const stateMeta: Record<AutomationRunState, { icon: typeof Clock; className: string }> = {
  queued: { icon: Clock, className: "text-muted-foreground" },
  done: { icon: CheckCircle2, className: "text-[var(--tag-green)]" },
  skipped: { icon: MinusCircle, className: "text-muted-foreground" },
  failed: { icon: AlertCircle, className: "text-destructive" },
};

const runFilters = ["all", "queued", "failed", "skipped", "done"] as const;
type RunFilter = (typeof runFilters)[number];

const knownActions = new Set(["set", "comment", "create_issue", "link", "notify", "start_agent"]);
const knownTriggers = new Set([
  "issue.created",
  "issue.changed",
  "issue.resolved",
  "issue.reopened",
  "comment.created",
  "issue.overdue",
  "pull.merged",
  "pull.failed",
  "pull.opened",
  "release.released",
  "schedule",
]);
const knownFields = new Set([
  "title",
  "description",
  "type_id",
  "status_id",
  "priority",
  "assignee_id",
  "parent_id",
  "sprint_id",
  "estimate",
  "start_date",
  "due_date",
  "label_ids",
  "release_ids",
  "links",
]);

// Matches maxRuleDepth in internal/service/automations.go. Runs beyond this are skipped to stop chains.
const maxChainDepth = 3;
// Matches startNote in internal/service/automation_run.go.
const noRunnerNote = "The agent has it, but has no runner that starts it";

function isNoRunnerStep(step: AutomationRun["steps"][number]): boolean {
  return (
    (step.do === "start_agent" || step.do === "create_issue") &&
    (step.note === noRunnerNote || step.note.endsWith(`. ${noRunnerNote}`))
  );
}

function hasNoRunnerWarning(run: AutomationRun): boolean {
  return run.state === "done" && run.steps.some(isNoRunnerStep);
}

function runFieldLabel(
  field: string,
  fields: Pick<CustomField, "id" | "name">[] | undefined,
): string {
  if (field.startsWith("field:")) {
    const id = field.slice(6);
    return (
      fields?.find((item) => item.id === id)?.name ?? t("settings.automations.summary.customField")
    );
  }
  if (knownFields.has(field)) {
    return t(`settings.automations.field.${field}` as "settings.automations.field.status_id");
  }
  return field;
}

function runEventLabel(
  run: Pick<AutomationRun, "on" | "field">,
  fields: Pick<CustomField, "id" | "name">[] | undefined,
): string {
  const event = knownTriggers.has(run.on)
    ? t(`settings.automations.trigger.${run.on}` as "settings.automations.trigger.issue.created")
    : run.on;
  if (run.on === "issue.changed" && run.field) {
    return t("settings.automations.run.eventWithField", {
      event,
      field: runFieldLabel(run.field, fields),
    });
  }
  return event;
}

function runCauseLabel(
  run: Pick<AutomationRun, "on" | "actor_id" | "automation">,
  people: Map<string, Parameters<typeof personName>[0]> | undefined,
): string | null {
  if (run.automation) return run.automation;
  if (run.actor_id) {
    if (!people) return null;
    const found = people.get(run.actor_id);
    return found ? personName(found) : t("common.unknownUser");
  }
  if (run.on === "schedule") return null;
  if (run.on === "pull.merged" || run.on === "pull.failed" || run.on === "pull.opened") {
    return "GitHub";
  }
  return "Kura";
}

export function RunsList({
  automation,
  onOpenIssue,
  showAutomationLink = false,
}: {
  automation: Pick<Automation, "id" | "project_id" | "runs_as_time_zone">;
  onOpenIssue?: () => void;
  showAutomationLink?: boolean;
}) {
  const workspace = use(WorkspaceContext);
  const project = useOptionalProject();
  const [filter, setFilter] = useState<RunFilter>("all");
  const queryState = filter === "all" ? undefined : filter;
  const runs = useAutomationRuns(automation.project_id, automation.id, true, queryState);
  const peopleQueryResult = useQuery({
    ...peopleQuery(workspace?.id ?? ""),
    enabled: Boolean(workspace),
  });
  const people = useMemo(
    () =>
      peopleQueryResult.data
        ? new Map(peopleQueryResult.data.map((person) => [person.id, person]))
        : undefined,
    [peopleQueryResult.data],
  );
  const items = runs.data?.pages.flat() ?? [];
  const fields = project?.fields;

  return (
    <>
      <div className="mb-3">
        <ToggleGroup
          type="single"
          variant="outline"
          size="sm"
          spacing={0}
          value={filter}
          onValueChange={(next) => setFilter(runFilters.find((item) => item === next) ?? filter)}
          aria-label={t("settings.automations.runsFilter")}
          className="max-w-full"
        >
          {runFilters.map((item) => (
            <ToggleGroupItem
              key={item}
              value={item}
              className="text-xs group-data-[spacing=0]/toggle-group:px-1.5 sm:text-sm sm:group-data-[spacing=0]/toggle-group:px-2.5"
            >
              {item === "all"
                ? t("settings.automations.runsFilterAll")
                : t(`settings.automations.runState.${item}`)}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
      </div>
      {runs.isPending && <ListSkeleton rows={4} />}
      {runs.isError && (
        <ErrorState error={runs.error} onRetry={() => void runs.refetch()} className="py-6" />
      )}
      {runs.data && items.length === 0 && (
        <p className="py-6 text-center text-muted-foreground text-sm">
          {t(
            filter === "all"
              ? "settings.automations.runsEmpty"
              : "settings.automations.runsEmptyFiltered",
          )}
        </p>
      )}
      {items.length > 0 && (
        <ul className="divide-y border-y">
          {items.map((run) => {
            const noRunner = hasNoRunnerWarning(run);
            const meta = stateMeta[run.state];
            const Icon = noRunner ? AlertTriangle : meta.icon;
            const stateClass = noRunner ? "text-[var(--tag-amber)]" : meta.className;
            const stateLabel = noRunner
              ? t("settings.automations.runState.doneNoRunner")
              : t(`settings.automations.runState.${run.state}`);
            const cause = runCauseLabel(run, people);
            const eventLine = [runEventLabel(run, fields), cause].filter(Boolean).join(" · ");
            return (
              <li key={run.id} className="grid gap-1.5 py-2.5 text-sm">
                <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                  <span
                    className={cn(
                      "inline-flex shrink-0 items-center gap-1 font-medium text-xs",
                      stateClass,
                    )}
                  >
                    <Icon aria-hidden="true" className="size-3.5" />
                    {stateLabel}
                  </span>
                  {run.issue_id && (
                    <button
                      type="button"
                      onClick={() => {
                        onOpenIssue?.();
                        if (run.issue_id) openIssue(run.issue_id);
                      }}
                      className="min-w-0 truncate rounded-sm text-left underline-offset-4 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                    >
                      {run.issue_key && (
                        <span className="mr-1.5 text-muted-foreground text-xs tabular-nums">
                          {run.issue_key}
                        </span>
                      )}
                      <span>{run.title || run.issue_id}</span>
                    </button>
                  )}
                  <span className="ml-auto flex min-w-0 max-w-full flex-wrap items-center justify-end gap-x-2 gap-y-0.5 text-muted-foreground text-xs tabular-nums">
                    {run.depth > 1 && run.depth <= maxChainDepth && (
                      <span title={t("settings.automations.run.depthHint", { max: maxChainDepth })}>
                        {t("settings.automations.run.depth", { depth: run.depth })}
                      </span>
                    )}
                    {run.more !== undefined && run.more > 0 && (
                      <span>{t("settings.automations.run.more", { count: run.more })}</span>
                    )}
                    <span className="inline-flex max-w-full flex-wrap items-center justify-end gap-x-1.5">
                      {run.starts_at && (
                        <span>
                          {t("settings.automations.run.startsAt", {
                            time: formatDateTimeInZone(run.starts_at, automation.runs_as_time_zone),
                          })}
                        </span>
                      )}
                      <span className="whitespace-nowrap">
                        {run.starts_at && (
                          <span aria-hidden="true" className="mr-1.5">
                            ·
                          </span>
                        )}
                        <span title={formatDateTime(run.created_at)}>
                          <RelativeTime value={run.created_at} />
                        </span>
                      </span>
                    </span>
                  </span>
                </div>
                {eventLine && (
                  <p className="break-words text-muted-foreground text-xs">{eventLine}</p>
                )}
                {run.reason && (
                  <p
                    className={cn(
                      "break-words text-xs",
                      run.state === "failed" ? "text-destructive" : "text-muted-foreground",
                    )}
                  >
                    {translateDetail(run.reason) ?? run.reason}
                  </p>
                )}
                {run.steps.length > 0 && (
                  <ul className="grid gap-1 border-l pl-3 text-muted-foreground text-xs">
                    {run.steps.map((step, index) => (
                      <li
                        // biome-ignore lint/suspicious/noArrayIndexKey: steps have no id and are fixed per run
                        key={index}
                        className={cn(
                          "break-words",
                          isNoRunnerStep(step) && "text-[var(--tag-amber)]",
                        )}
                      >
                        <span
                          className={cn(
                            "font-medium",
                            isNoRunnerStep(step) ? "text-[var(--tag-amber)]" : "text-foreground",
                          )}
                        >
                          {knownActions.has(step.do)
                            ? t(
                                `settings.automations.action.${step.do}` as "settings.automations.action.set",
                              )
                            : step.do}
                        </span>
                        {step.note && `: ${translateDetail(step.note) ?? step.note}`}
                      </li>
                    ))}
                  </ul>
                )}
                {showAutomationLink && run.state === "failed" && workspace && project && (
                  <div>
                    <Link
                      to="/settings/w/$slug/p/$projectKey/automations/$automationId"
                      params={{
                        slug: workspace.slug,
                        projectKey: project.key,
                        automationId: automation.id,
                      }}
                      onClick={() => onOpenIssue?.()}
                      className="inline-flex items-center gap-1 rounded-sm font-medium text-xs underline-offset-4 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                    >
                      {t("settings.automations.run.openAutomation")}
                      <ArrowUpRight aria-hidden="true" className="size-3.5" />
                    </Link>
                  </div>
                )}
              </li>
            );
          })}
        </ul>
      )}
      {runs.hasNextPage && (
        <div className="flex justify-center pt-3">
          <Button
            variant="outline"
            size="sm"
            pending={runs.isFetchingNextPage}
            onClick={() => void runs.fetchNextPage()}
          >
            {t("settings.automations.runs.more")}
          </Button>
        </div>
      )}
    </>
  );
}
