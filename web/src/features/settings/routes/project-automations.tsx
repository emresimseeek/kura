import { useQueries } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  AlertTriangle,
  ArrowRight,
  Bell,
  Bot,
  CalendarClock,
  History,
  type LucideIcon,
  Pencil,
  Plus,
  Tag,
  Trash2,
  Zap,
} from "lucide-react";
import { useId, useMemo, useRef, useState } from "react";
import { toast } from "sonner";
import { useAccount } from "@/api/account";
import { useAutomations, useDeleteAutomation, useUpdateAutomation } from "@/api/automations";
import { ApiError } from "@/api/client";
import { issueQuery } from "@/api/issues";
import { useLabels } from "@/api/labels";
import { useFindUser, useMembers } from "@/api/members";
import { useReleases, useSprints } from "@/api/planning";
import { canWriteProject } from "@/api/projects";
import type { Automation, IssueDetail } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { EmptyState } from "@/components/empty-state";
import { Actions } from "@/components/layout";
import { RowMenu } from "@/components/row-menu";
import { Button } from "@/components/ui/button";
import { DropdownMenuItem, DropdownMenuSeparator } from "@/components/ui/dropdown-menu";
import { Switch } from "@/components/ui/switch";
import { useProject, useWorkspace } from "@/features/shell";
import { t, translateDetail } from "@/i18n";
import { errorMessage } from "@/lib/errors";
import { formatDateTime, formatDateTimeInZone, formatRelative } from "@/lib/format";
import { personName } from "@/lib/person";
import { type AutomationExampleId, resolveAutomationExamples } from "../automations/examples";
import { RunsDialog } from "../automations/runs-dialog";
import { summarizeAutomation } from "../automations/summary";
import { Loaded, Rows } from "../components/layout";
import { SettingsPage } from "../settings-page";
import { RowsSkeleton } from "../skeletons";

const exampleIcons: Record<AutomationExampleId, LucideIcon> = {
  "urgent-bug-agent": Bot,
  "overdue-notify-managers": Bell,
  "weekly-issue": CalendarClock,
  "status-add-label": Tag,
};

function collectParentRefs(rules: Pick<Automation, "trigger" | "condition">[]): string[] {
  const refs = new Set<string>();
  const add = (raw: string) => {
    if (raw && raw !== "none") refs.add(raw);
  };
  for (const rule of rules) {
    if (rule.trigger.on === "issue.changed" && rule.trigger.field === "parent_id") {
      for (const value of rule.trigger.from ?? []) add(value);
      for (const value of rule.trigger.to ?? []) add(value);
    }
    const cond = rule.condition?.parent_id;
    if (cond) {
      const body = cond.startsWith("!") ? cond.slice(1) : cond;
      for (const part of body.split(/(?<!\\),/)) {
        add(part.replaceAll("\\,", ","));
      }
    }
  }
  return [...refs].sort();
}

const combineIssues = (results: { data?: { id: string; key: string } }[]) =>
  results.flatMap((result) => (result.data ? [result.data] : []));

export default function ProjectAutomationsRoute() {
  const account = useAccount();
  const project = useProject();
  const workspace = useWorkspace();
  const canWrite = canWriteProject(project);
  const locked = !canWrite || project.archived_at !== null;
  const automations = useAutomations(project.id);
  const update = useUpdateAutomation(project.id);
  const remove = useDeleteAutomation(project.id);
  const labels = useLabels(workspace.id).data;
  const sprints = useSprints(project.id).data;
  const releases = useReleases(project.id).data;
  const members = useMembers(workspace.id).data;
  const findUser = useFindUser(workspace.id);

  const [runsOf, setRunsOf] = useState<Automation | null>(null);
  const [enabling, setEnabling] = useState<Automation | null>(null);
  const [removing, setRemoving] = useState<Automation | null>(null);
  const enablingBusyRef = useRef(false);
  const examplesHeadingId = useId();
  const examples = resolveAutomationExamples({ project, labels, members, meId: account.id });

  const parentRefs = useMemo(() => collectParentRefs(automations.data ?? []), [automations.data]);
  const parentQueries = useMemo(
    () =>
      parentRefs.map((ref) => ({
        ...issueQuery(workspace.id, ref),
        select: (issue: IssueDetail) => ({ id: ref, key: issue.key }),
      })),
    [workspace.id, parentRefs],
  );
  const parentIssues = useQueries({
    queries: parentQueries,
    combine: combineIssues,
  });

  const lookup = useMemo(
    () => ({
      statuses: project.statuses,
      types: project.types,
      labels,
      sprints,
      releases,
      fields: project.fields,
      users: members?.map((m) => m.user),
      issues: parentIssues,
    }),
    [
      project.statuses,
      project.types,
      project.fields,
      labels,
      sprints,
      releases,
      members,
      parentIssues,
    ],
  );

  const toggleEnabled = (rule: Automation, enabled: boolean) => {
    // Turning on someone else's rule transfers runs_as to the caller on the server; confirm first.
    if (enabled && rule.runs_as !== account.id) {
      setEnabling(rule);
      return;
    }
    update.mutate(
      { id: rule.id, input: { enabled, revision: rule.revision } },
      {
        onError: (err) => {
          if (err instanceof ApiError && err.code === "stale") {
            toast.error(t("settings.automations.conflict"));
            void automations.refetch();
            return;
          }
          toast.error(errorMessage(err));
        },
      },
    );
  };

  const enablingActor = enabling?.runs_as ? findUser(enabling.runs_as) : undefined;
  const enablingDescription = enabling
    ? enabling.runs_as
      ? t("settings.automations.takeoverSwitch", {
          old: enablingActor ? personName(enablingActor) : t("common.unknownUser"),
          you: account.name,
        })
      : t("settings.automations.takeoverSwitchNobody", { you: account.name })
    : "";
  const pendingId = update.isPending ? update.variables?.id : undefined;

  return (
    <SettingsPage
      title={t("settings.page.automations")}
      howTo="automations"
      description={canWrite ? undefined : t("settings.automations.readOnly")}
      actions={
        !locked ? (
          <Button size="sm" asChild>
            <Link
              to="/settings/w/$slug/p/$projectKey/automations/new"
              params={{ slug: workspace.slug, projectKey: project.key }}
            >
              <Plus aria-hidden="true" className="bar-icon" />
              {t("settings.automations.add")}
            </Link>
          </Button>
        ) : undefined
      }
    >
      <Loaded query={automations} skeleton={<RowsSkeleton two rows={3} icons={2} />}>
        {(items) => {
          if (items.length === 0) {
            return (
              <div className="flex grow flex-col justify-center gap-8 py-8">
                <EmptyState
                  icon={Zap}
                  title={t("settings.automations.empty")}
                  description={t("settings.automations.emptyHint")}
                  className="grow-0 py-0"
                  action={
                    !locked ? (
                      <Button variant="outline" asChild>
                        <Link
                          to="/settings/w/$slug/p/$projectKey/automations/new"
                          params={{ slug: workspace.slug, projectKey: project.key }}
                        >
                          {t("settings.automations.add")}
                        </Link>
                      </Button>
                    ) : undefined
                  }
                />
                {!locked && (
                  <section aria-labelledby={examplesHeadingId} className="grid gap-3">
                    <h2
                      id={examplesHeadingId}
                      className="font-medium text-muted-foreground text-xs"
                    >
                      {t("settings.automations.examplesTitle")}
                    </h2>
                    <div className="grid grid-cols-1 gap-3 @xl:grid-cols-2">
                      {examples.map((example) => {
                        const ExampleIcon = exampleIcons[example.id];
                        return (
                          <Link
                            key={example.id}
                            to="/settings/w/$slug/p/$projectKey/automations/new"
                            params={{ slug: workspace.slug, projectKey: project.key }}
                            search={{ example: example.id }}
                            className="group flex min-w-0 flex-col gap-1.5 rounded-lg border bg-background p-4 text-left outline-none transition-colors hover:bg-muted/50 focus-visible:ring-2 focus-visible:ring-ring"
                          >
                            <div className="flex items-start justify-between gap-2">
                              <span className="flex min-w-0 items-start gap-2 font-medium text-foreground text-sm">
                                <ExampleIcon
                                  aria-hidden="true"
                                  className="mt-0.5 size-4 shrink-0 text-muted-foreground"
                                />
                                <span className="min-w-0 break-words">{example.title}</span>
                              </span>
                              <ArrowRight
                                aria-hidden="true"
                                className="mt-0.5 size-4 shrink-0 text-muted-foreground transition-transform group-hover:translate-x-0.5"
                              />
                            </div>
                            <p className="break-words text-muted-foreground text-xs leading-relaxed">
                              {example.description}
                            </p>
                            {example.missingText && (
                              <p className="mt-0.5 flex items-start gap-1.5 break-words text-[var(--tag-amber)] text-xs">
                                <AlertTriangle
                                  aria-hidden="true"
                                  className="mt-0.5 size-3.5 shrink-0"
                                />
                                <span>{example.missingText}</span>
                              </p>
                            )}
                          </Link>
                        );
                      })}
                    </div>
                  </section>
                )}
              </div>
            );
          }

          return (
            <Rows
              items={items}
              rowKey={(rule) => rule.id}
              empty={{
                icon: Zap,
                title: t("settings.automations.empty"),
              }}
            >
              {(rule) => {
                const actor = rule.runs_as ? findUser(rule.runs_as) : undefined;
                const actorText = rule.runs_as
                  ? t("settings.automations.actsFor", {
                      name: actor ? personName(actor) : t("common.unknownUser"),
                    })
                  : t("settings.automations.actsForNobody");
                const timing = rule.last_run_at
                  ? t("settings.automations.lastRun", {
                      when: formatRelative(rule.last_run_at),
                    })
                  : rule.next_run_at
                    ? t("settings.automations.nextRun", {
                        // "Tomorrow" would be all that a relative time says about the day after it.
                        when: formatDateTimeInZone(rule.next_run_at, rule.runs_as_time_zone),
                      })
                    : t("settings.automations.neverRun");
                const ruleParams = {
                  slug: workspace.slug,
                  projectKey: project.key,
                  automationId: rule.id,
                };

                return (
                  <div className="grid min-w-0 flex-1 grid-cols-[minmax(0,1fr)_auto] items-start gap-x-3 gap-y-1 py-2 @xl:items-center @xl:gap-y-0.5">
                    <div className="flex min-h-7 min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5 @xl:min-h-0">
                      <Link
                        to="/settings/w/$slug/p/$projectKey/automations/$automationId"
                        params={ruleParams}
                        className="min-w-0 break-words rounded-sm font-medium outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
                      >
                        {rule.name}
                      </Link>
                      {rule.failures > 0 && (
                        <span className="shrink-0 text-destructive text-xs tabular-nums">
                          {t("settings.automations.failures", { count: rule.failures })}
                        </span>
                      )}
                    </div>
                    <Actions className="shrink-0 gap-3 text-muted-foreground @xl:row-span-2 @xl:self-center">
                      <Switch
                        checked={rule.enabled}
                        disabled={locked || pendingId === rule.id}
                        aria-label={t("settings.automations.enableItem", { name: rule.name })}
                        onCheckedChange={(enabled) => toggleEnabled(rule, enabled)}
                      />
                      <RowMenu label={t("common.actionsFor", { name: rule.name })}>
                        <DropdownMenuItem onSelect={() => setRunsOf(rule)}>
                          <History aria-hidden="true" />
                          {t("settings.automations.runs")}
                        </DropdownMenuItem>
                        {!locked && (
                          <>
                            <DropdownMenuItem asChild>
                              <Link
                                to="/settings/w/$slug/p/$projectKey/automations/$automationId"
                                params={ruleParams}
                              >
                                <Pencil aria-hidden="true" />
                                {t("common.edit")}
                              </Link>
                            </DropdownMenuItem>
                            <DropdownMenuSeparator />
                            <DropdownMenuItem
                              variant="destructive"
                              onSelect={() => setRemoving(rule)}
                            >
                              <Trash2 aria-hidden="true" />
                              {t("common.delete")}
                            </DropdownMenuItem>
                          </>
                        )}
                      </RowMenu>
                    </Actions>
                    <div className="col-span-2 grid min-w-0 gap-0.5 @xl:col-span-1 @xl:col-start-1">
                      <p className="break-words text-muted-foreground text-xs">
                        {summarizeAutomation(rule, lookup)}
                      </p>
                      <p
                        className="break-words text-muted-foreground text-xs tabular-nums"
                        title={
                          rule.last_run_at
                            ? formatDateTime(rule.last_run_at)
                            : rule.next_run_at
                              ? formatDateTimeInZone(rule.next_run_at, rule.runs_as_time_zone)
                              : undefined
                        }
                      >
                        {[actorText, timing].join(" · ")}
                      </p>
                      {rule.off_reason && (
                        <p className="flex items-start gap-1.5 break-words text-[var(--tag-amber)] text-xs">
                          <AlertTriangle aria-hidden="true" className="mt-0.5 size-3.5 shrink-0" />
                          <span>{translateDetail(rule.off_reason) ?? rule.off_reason}</span>
                        </p>
                      )}
                    </div>
                  </div>
                );
              }}
            </Rows>
          );
        }}
      </Loaded>

      {runsOf && <RunsDialog automation={runsOf} onClose={() => setRunsOf(null)} />}

      <ConfirmDialog
        open={enabling !== null}
        onOpenChange={(open) => {
          if (!open && enablingBusyRef.current) return;
          if (!open) setEnabling(null);
        }}
        title={t("settings.automations.enableTitle", { name: enabling?.name ?? "" })}
        description={enablingDescription}
        confirmLabel={t("settings.automations.enable")}
        destructive={false}
        onConfirm={async () => {
          if (!enabling) return;
          enablingBusyRef.current = true;
          try {
            await update.mutateAsync({
              id: enabling.id,
              input: { enabled: true, revision: enabling.revision },
            });
          } catch (err) {
            if (err instanceof ApiError && err.code === "stale") {
              toast.error(t("settings.automations.conflict"));
              void automations.refetch();
              return;
            }
            throw err;
          } finally {
            enablingBusyRef.current = false;
          }
        }}
      />

      <ConfirmDialog
        open={removing !== null}
        onOpenChange={(open) => !open && setRemoving(null)}
        title={t("settings.deleteTitle", { name: removing?.name ?? "" })}
        description={t("settings.automations.deleteHint")}
        confirmLabel={t("common.delete")}
        onConfirm={() => remove.mutateAsync(removing?.id ?? "")}
      />
    </SettingsPage>
  );
}
