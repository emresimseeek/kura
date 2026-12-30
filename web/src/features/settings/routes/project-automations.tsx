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
import { useId, useMemo, useState } from "react";
import { toast } from "sonner";
import { useAccount } from "@/api/account";
import { useAutomations, useDeleteAutomation, useUpdateAutomation } from "@/api/automations";
import { ApiError } from "@/api/client";
import { useLabels } from "@/api/labels";
import { useFindUser, useMembers } from "@/api/members";
import { useReleases, useSprints } from "@/api/planning";
import { canWriteProject } from "@/api/projects";
import type { Automation } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { EmptyState } from "@/components/empty-state";
import { IconButton } from "@/components/icon-button";
import { Actions } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useProject, useWorkspace } from "@/features/shell";
import { t, translateDetail } from "@/i18n";
import { errorMessage } from "@/lib/errors";
import { formatDateTime, formatRelative } from "@/lib/format";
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

export default function ProjectAutomationsRoute() {
  const project = useProject();
  const workspace = useWorkspace();
  const account = useAccount();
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
  const [removing, setRemoving] = useState<Automation | null>(null);
  const examplesHeadingId = useId();
  const examples = resolveAutomationExamples({ project, labels, members, meId: account.id });

  const lookup = useMemo(
    () => ({
      statuses: project.statuses,
      types: project.types,
      labels,
      sprints,
      releases,
      fields: project.fields,
      users: members?.map((m) => m.user),
    }),
    [project.statuses, project.types, project.fields, labels, sprints, releases, members],
  );

  const toggleEnabled = (rule: Automation, enabled: boolean) => {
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
      <Loaded query={automations} skeleton={<RowsSkeleton two rows={3} icons={3} />}>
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
                        when: formatDateTime(rule.next_run_at),
                      })
                    : t("settings.automations.neverRun");
                const ruleParams = {
                  slug: workspace.slug,
                  projectKey: project.key,
                  automationId: rule.id,
                };

                return (
                  <div className="flex min-w-0 flex-1 flex-wrap items-start gap-x-3 gap-y-2 py-2 sm:flex-nowrap sm:items-center">
                    <div className="grid min-w-0 flex-1 gap-0.5">
                      <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
                        <Link
                          to="/settings/w/$slug/p/$projectKey/automations/$automationId"
                          params={ruleParams}
                          className="min-w-0 truncate rounded-sm font-medium outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
                        >
                          {rule.name}
                        </Link>
                        {rule.failures > 0 && (
                          <span className="shrink-0 text-destructive text-xs tabular-nums">
                            {t("settings.automations.failures", { count: rule.failures })}
                          </span>
                        )}
                      </div>
                      <p className="break-words text-muted-foreground text-xs">
                        {summarizeAutomation(rule, lookup)}
                      </p>
                      <p
                        className="break-words text-muted-foreground text-xs tabular-nums"
                        title={
                          rule.last_run_at
                            ? formatDateTime(rule.last_run_at)
                            : rule.next_run_at
                              ? formatDateTime(rule.next_run_at)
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
                    <Actions className="shrink-0">
                      <Switch
                        checked={rule.enabled}
                        disabled={locked}
                        aria-label={t("settings.automations.enabled")}
                        onCheckedChange={(enabled) => toggleEnabled(rule, enabled)}
                      />
                      <IconButton
                        label={t("settings.automations.runsTitle", { name: rule.name })}
                        onClick={() => setRunsOf(rule)}
                      >
                        <History aria-hidden="true" />
                      </IconButton>
                      {!locked && (
                        <>
                          <Tooltip>
                            <TooltipTrigger asChild>
                              <Button variant="ghost" size="icon-sm" asChild>
                                <Link
                                  to="/settings/w/$slug/p/$projectKey/automations/$automationId"
                                  params={ruleParams}
                                  aria-label={t("settings.editItem", { name: rule.name })}
                                >
                                  <Pencil aria-hidden="true" />
                                </Link>
                              </Button>
                            </TooltipTrigger>
                            <TooltipContent>
                              {t("settings.editItem", { name: rule.name })}
                            </TooltipContent>
                          </Tooltip>
                          <IconButton
                            label={t("settings.deleteItem", { name: rule.name })}
                            onClick={() => setRemoving(rule)}
                          >
                            <Trash2 aria-hidden="true" />
                          </IconButton>
                        </>
                      )}
                    </Actions>
                  </div>
                );
              }}
            </Rows>
          );
        }}
      </Loaded>

      {runsOf && <RunsDialog automation={runsOf} onClose={() => setRunsOf(null)} />}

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
