import { AlertCircle, ChevronDown, Trash2 } from "lucide-react";
import { useId, useState } from "react";
import { toast } from "sonner";
import { useAccount } from "@/api/account";
import { isApiError } from "@/api/client";
import { useStartImport, useUpdateImportMapping } from "@/api/imports";
import { useMembers } from "@/api/members";
import type {
  ImportConnection,
  ImportRun,
  JiraDryRunPerson,
  JiraMappingInput,
  JiraPersonChoice,
  JiraPriority,
  JiraStatusCategory,
  JiraTypeLevel,
  Workspace,
} from "@/api/types";
import { canManageWorkspace } from "@/api/workspaces";
import { Choice } from "@/components/choice";
import { FormError } from "@/components/error-state";
import { Actions, Section } from "@/components/layout";
import { TextField } from "@/components/text-field";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { CheckRow, SelectField } from "@/features/settings/components/form";
import { t } from "@/i18n";
import { formatBytes, formatNumber } from "@/lib/format";
import { cn } from "@/lib/utils";
import { ReplaceTokenForm } from "./connect-step";
import { dryRunItemText, jiraErrorMessages, refusalText } from "./format";

function FoldedList({
  title,
  items,
}: {
  title: string;
  items: { key: string; text: string; count: number }[];
}) {
  const [open, setOpen] = useState(false);
  const id = useId();
  if (items.length === 0) return null;
  return (
    <div className="min-w-0">
      <Button
        type="button"
        variant="ghost"
        size="sm"
        edge="start"
        aria-expanded={open}
        aria-controls={id}
        className="font-normal text-muted-foreground"
        onClick={() => setOpen((prev) => !prev)}
      >
        {title}
        <ChevronDown
          aria-hidden="true"
          className={cn(
            "transition-transform duration-(--motion-menu) ease-(--motion-ease)",
            open && "rotate-180",
          )}
        />
      </Button>
      <ul id={id} hidden={!open} className="mt-1 divide-y border-y">
        {items.map((item) => (
          <li
            key={item.key}
            className="flex min-w-0 items-start justify-between gap-4 py-2 text-sm"
          >
            <span className="min-w-0 break-words text-foreground">{item.text}</span>
            {item.count > 0 && (
              <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
                {formatNumber(item.count)}
              </span>
            )}
          </li>
        ))}
      </ul>
    </div>
  );
}

const knownMatchReasons = new Set([
  "email_match",
  "own_account",
  "email_unverified",
  "not_member",
  "disabled",
  "requires_browser_manager",
  "manual",
  "unmatched",
  "email_missing",
  "email_masked",
]);

function matchReasonText(reason: string): string {
  if (knownMatchReasons.has(reason)) {
    return t(`imports.jira.people.reason.${reason}` as "imports.jira.people.reason.unmatched");
  }
  return reason;
}

export function DryRunStep({
  workspace,
  run,
  connection,
  onStarted,
  onDelete,
}: {
  workspace: Workspace;
  run: ImportRun;
  connection: ImportConnection | undefined;
  onStarted: (next: ImportRun) => void;
  onDelete: () => void;
}) {
  const account = useAccount();
  const manage = canManageWorkspace(workspace);
  const membersQuery = useMembers(workspace.id);
  const saveMapping = useUpdateImportMapping(workspace.id, run.id);
  const startImport = useStartImport(workspace.id);

  const dryRun = run.dry_run;
  const [targetKey, setTargetKey] = useState(
    run.mapping.target_key || dryRun?.suggested_key || run.target_key || run.source_key,
  );
  const [types, setTypes] = useState<Record<string, string>>(() => {
    const out: Record<string, string> = { ...run.mapping.types };
    for (const item of dryRun?.types ?? []) out[item.id] ??= item.level;
    return out;
  });
  const [statuses, setStatuses] = useState<Record<string, string>>(() => {
    const out: Record<string, string> = { ...run.mapping.statuses };
    for (const item of dryRun?.statuses ?? []) {
      if (!item.added) out[item.id] ??= item.category;
    }
    return out;
  });
  const [priorities, setPriorities] = useState<Record<string, string>>(() => {
    const out: Record<string, string> = { ...run.mapping.priorities };
    for (const item of dryRun?.priorities ?? []) out[item.name] ??= item.priority;
    return out;
  });
  const [pointsField, setPointsField] = useState(
    run.mapping.points_field ?? dryRun?.special_fields.points_field_id ?? "",
  );
  const [startDateField, setStartDateField] = useState(
    run.mapping.start_date_field ?? dryRun?.special_fields.start_date_field_id ?? "",
  );
  const [includeHistory, setIncludeHistory] = useState(run.mapping.include_history);

  // Manager-only controls start off before the first save, and restore saved choices on return.
  const [creditOthers, setCreditOthers] = useState(manage && run.mapping.credit_others);
  const [onlyOwnPeople, setOnlyOwnPeople] = useState(manage && !run.outside);
  const [peopleDraft, setPeopleDraft] = useState<Record<string, JiraPersonChoice>>(() => {
    const out: Record<string, JiraPersonChoice> = {};
    for (const p of dryRun?.people ?? []) {
      out[p.jira_key] = { user_id: p.user_id, add_to_project: p.add_to_project };
    }
    return out;
  });
  const [dirty, setDirty] = useState(false);

  if (!dryRun) return null;

  const humanMembers = (membersQuery.data ?? []).filter(
    (m) => m.user.kind === "human" && m.user.disabled_at === null,
  );
  const memberRoleById = new Map(humanMembers.map((m) => [m.user.id, m.role]));

  const hasStandard = dryRun.types.some((item) => (types[item.id] ?? item.level) === "standard");
  const missingTokenError = isApiError(startImport.error, "import_token_missing");
  const hasToken = (connection?.has_token ?? false) && !missingTokenError;

  const buildPeoplePayload = (): Record<string, JiraPersonChoice> => {
    const out: Record<string, JiraPersonChoice> = {};
    for (const p of dryRun.people) {
      const draft = peopleDraft[p.jira_key] ?? { user_id: "", add_to_project: false };
      if (manage && creditOthers) {
        const isViewer = draft.user_id ? memberRoleById.get(draft.user_id) === "viewer" : false;
        out[p.jira_key] = {
          user_id: draft.user_id,
          add_to_project: Boolean(draft.user_id) && !isViewer && draft.add_to_project,
        };
      } else {
        out[p.jira_key] = {
          user_id: draft.user_id === account.id ? account.id : "",
          add_to_project: false,
        };
      }
    }
    return out;
  };

  const buildMapping = (): JiraMappingInput => ({
    target_key: targetKey.trim().toUpperCase(),
    types,
    statuses,
    priorities,
    points_field: pointsField,
    start_date_field: startDateField,
    people: buildPeoplePayload(),
    include_history: includeHistory,
    ...(manage ? { credit_others: creditOthers, outside: !onlyOwnPeople } : {}),
  });

  const handleSaveMapping = () => {
    saveMapping.mutate(buildMapping(), {
      onSuccess: (updated) => {
        setCreditOthers(manage && updated.mapping.credit_others);
        setOnlyOwnPeople(manage && !updated.outside);
        if (updated.dry_run) {
          const synced: Record<string, JiraPersonChoice> = {};
          for (const p of updated.dry_run.people) {
            synced[p.jira_key] = { user_id: p.user_id, add_to_project: p.add_to_project };
          }
          setPeopleDraft(synced);
        }
        setDirty(false);
        toast.success(t("imports.jira.dryRun.mappingSaved"));
      },
    });
  };

  const handleStart = () => {
    startImport.mutate(
      {
        id: run.id,
        input: {
          ...buildMapping(),
          outside: manage ? !onlyOwnPeople : true,
        },
      },
      { onSuccess: onStarted },
    );
  };

  const mark = () => setDirty(true);
  const c = dryRun.counts;
  const countRows: [string, string][] = [
    [t("imports.jira.dryRun.count.issues"), formatNumber(c.issues)],
    ...(c.restricted_issues > 0
      ? [
          [t("imports.jira.dryRun.count.restricted_issues"), formatNumber(c.restricted_issues)] as [
            string,
            string,
          ],
        ]
      : []),
    [t("imports.jira.dryRun.count.comments"), formatNumber(c.comments)],
    ...(c.internal_comments > 0
      ? [
          [t("imports.jira.dryRun.count.internal_comments"), formatNumber(c.internal_comments)] as [
            string,
            string,
          ],
        ]
      : []),
    ...(c.restricted_comments > 0
      ? [
          [
            t("imports.jira.dryRun.count.restricted_comments"),
            formatNumber(c.restricted_comments),
          ] as [string, string],
        ]
      : []),
    [t("imports.jira.dryRun.count.worklogs"), formatNumber(c.worklogs)],
    [t("imports.jira.dryRun.count.links"), formatNumber(c.links)],
    ...(c.cross_project_links > 0
      ? [
          [
            t("imports.jira.dryRun.count.cross_project_links"),
            formatNumber(c.cross_project_links),
          ] as [string, string],
        ]
      : []),
    [t("imports.jira.dryRun.count.files"), formatNumber(c.files)],
    ...(c.file_bytes > 0
      ? [[t("imports.jira.dryRun.count.file_bytes"), formatBytes(c.file_bytes)] as [string, string]]
      : []),
    ...(dryRun.disk_free_bytes !== null
      ? [
          [t("imports.jira.dryRun.count.disk_free"), formatBytes(dryRun.disk_free_bytes)] as [
            string,
            string,
          ],
        ]
      : []),
    [t("imports.jira.dryRun.count.labels"), formatNumber(c.labels)],
    ...(c.components > 0
      ? [
          [t("imports.jira.dryRun.count.components"), formatNumber(c.components)] as [
            string,
            string,
          ],
        ]
      : []),
    [t("imports.jira.dryRun.count.versions"), formatNumber(c.versions)],
    [t("imports.jira.dryRun.count.sprints"), formatNumber(c.sprints)],
    ...(c.watchers > 0
      ? [[t("imports.jira.dryRun.count.watchers"), formatNumber(c.watchers)] as [string, string]]
      : []),
    ...(c.votes > 0
      ? [[t("imports.jira.dryRun.count.votes"), formatNumber(c.votes)] as [string, string]]
      : []),
  ];

  const pointsCandidates = dryRun.special_fields.points_candidates ?? [];
  const startDateCandidates = dryRun.special_fields.start_date_candidates ?? [];

  const updatePerson = (jiraKey: string, patch: Partial<JiraPersonChoice>) => {
    setPeopleDraft((prev) => ({
      ...prev,
      [jiraKey]: { ...(prev[jiraKey] ?? { user_id: "", add_to_project: false }), ...patch },
    }));
    mark();
  };

  return (
    <div className="grid min-w-0 grid-cols-1 gap-8">
      {!dryRun.ready_to_start ? (
        <Alert variant="destructive">
          <AlertCircle aria-hidden="true" />
          <AlertTitle>{t("imports.jira.dryRun.blocked")}</AlertTitle>
          {dryRun.refused.length > 0 && (
            <AlertDescription>
              <ul className="mt-1 grid gap-1">
                {dryRun.refused.map((item, idx) => (
                  // biome-ignore lint/suspicious/noArrayIndexKey: refusal entries have no unique id
                  <li key={`${item.code}-${idx}`} className="break-words">
                    {refusalText(item)}
                  </li>
                ))}
              </ul>
            </AlertDescription>
          )}
        </Alert>
      ) : (
        <Alert>
          <AlertTitle>{t("imports.jira.dryRun.ready")}</AlertTitle>
          <AlertDescription>
            {`${run.source_key} · ${dryRun.project.name || run.source_name}`}
          </AlertDescription>
        </Alert>
      )}

      {connection && !hasToken && (
        <ReplaceTokenForm
          workspaceId={workspace.id}
          connection={connection}
          onSaved={() => startImport.reset()}
        />
      )}

      <Section title={t("imports.jira.dryRun.countsTitle")}>
        <dl className="grid min-w-0 grid-cols-2 gap-x-6 gap-y-2 border-y py-3 @xl:grid-cols-3 @4xl:grid-cols-4">
          {countRows.map(([label, value]) => (
            <div key={label} className="min-w-0">
              <dt className="text-muted-foreground text-xs">{label}</dt>
              <dd className="font-medium tabular-nums">{value}</dd>
            </div>
          ))}
        </dl>
        <div className="grid grid-cols-1 gap-1">
          {dryRun.ready_to_start && dryRun.refused.length > 0 && (
            <FoldedList
              title={t("imports.jira.dryRun.refused", { count: dryRun.refused.length })}
              items={dryRun.refused.map((r, idx) => ({
                key: `${r.code}-${idx}`,
                text: refusalText(r),
                count: 0,
              }))}
            />
          )}
          <FoldedList
            title={t("imports.jira.dryRun.leftOut", { count: dryRun.left_out.length })}
            items={dryRun.left_out.map((item, idx) => ({
              key: `${item.kind}-${idx}`,
              text: dryRunItemText(item),
              count: item.count,
            }))}
          />
          <FoldedList
            title={t("imports.jira.dryRun.warnings", { count: dryRun.warnings.length })}
            items={dryRun.warnings.map((item, idx) => ({
              key: `${item.kind}-${idx}`,
              text: dryRunItemText(item),
              count: item.count,
            }))}
          />
        </div>
      </Section>

      <Section title={t("imports.jira.map.title")}>
        <div className="grid min-w-0 grid-cols-1 gap-6">
          <TextField
            label={t("imports.jira.dryRun.targetKey")}
            description={t("imports.jira.dryRun.targetKeyHint", { source: run.source_key })}
            value={targetKey}
            maxLength={10}
            onChange={(event) => {
              setTargetKey(event.target.value.toUpperCase());
              mark();
            }}
          />

          <Section title={t("imports.jira.map.types")} level={3}>
            <ul className="divide-y border-y">
              {dryRun.types.map((item) => (
                <li
                  key={item.id}
                  className="grid min-w-0 grid-cols-1 gap-2 py-2 @xl:grid-cols-[minmax(0,1fr)_12rem] @xl:items-center"
                >
                  <span className="min-w-0 truncate text-sm">{item.name}</span>
                  <Choice<JiraTypeLevel>
                    label={item.name}
                    value={(types[item.id] ?? item.level) as JiraTypeLevel}
                    onChange={(value) => {
                      setTypes((prev) => ({ ...prev, [item.id]: value }));
                      mark();
                    }}
                    options={[
                      { value: "epic", label: t("imports.jira.map.level.epic") },
                      { value: "standard", label: t("imports.jira.map.level.standard") },
                      { value: "subtask", label: t("imports.jira.map.level.subtask") },
                    ]}
                    className="w-full"
                  />
                </li>
              ))}
            </ul>
            {!hasStandard && (
              <p role="alert" className="text-destructive text-sm">
                {t("imports.jira.map.levelHint")}
              </p>
            )}
          </Section>

          <Section title={t("imports.jira.map.statuses")} level={3}>
            <ul className="divide-y border-y">
              {dryRun.statuses.map((item) => (
                <li
                  key={item.id}
                  className="grid min-w-0 grid-cols-1 gap-2 py-2 @xl:grid-cols-[minmax(0,1fr)_12rem] @xl:items-center"
                >
                  <div className="flex min-w-0 items-center gap-2">
                    <span className="min-w-0 truncate text-sm">{item.name}</span>
                    {item.added && (
                      <Badge variant="outline">{t("imports.jira.map.statusesAdded")}</Badge>
                    )}
                  </div>
                  <Choice<JiraStatusCategory>
                    label={item.name}
                    value={(statuses[item.id] ?? item.category) as JiraStatusCategory}
                    disabled={item.added}
                    onChange={(value) => {
                      setStatuses((prev) => ({ ...prev, [item.id]: value }));
                      mark();
                    }}
                    options={[
                      { value: "backlog", label: t("common.category.backlog") },
                      { value: "todo", label: t("common.category.todo") },
                      { value: "in_progress", label: t("common.category.in_progress") },
                      { value: "done", label: t("common.category.done") },
                    ]}
                    className="w-full"
                  />
                </li>
              ))}
            </ul>
          </Section>

          {dryRun.priorities.length > 0 && (
            <Section title={t("imports.jira.map.priorities")} level={3}>
              <ul className="divide-y border-y">
                {dryRun.priorities.map((item) => (
                  <li
                    key={item.name}
                    className="grid min-w-0 grid-cols-1 gap-2 py-2 @xl:grid-cols-[minmax(0,1fr)_12rem] @xl:items-center"
                  >
                    <span className="min-w-0 truncate text-sm">{item.name}</span>
                    <Choice<JiraPriority>
                      label={item.name}
                      value={(priorities[item.name] ?? item.priority) as JiraPriority}
                      onChange={(value) => {
                        setPriorities((prev) => ({ ...prev, [item.name]: value }));
                        mark();
                      }}
                      options={[
                        { value: "none", label: t("common.priority.none") },
                        { value: "low", label: t("common.priority.low") },
                        { value: "medium", label: t("common.priority.medium") },
                        { value: "high", label: t("common.priority.high") },
                        { value: "urgent", label: t("common.priority.urgent") },
                      ]}
                      className="w-full"
                    />
                  </li>
                ))}
              </ul>
              {dryRun.priority_merges.length > 0 && (
                <ul className="grid gap-1 text-muted-foreground text-xs">
                  {dryRun.priority_merges.map((merge) => (
                    <li key={merge.priority}>
                      {t("imports.jira.map.priorityMerged", {
                        priority: t(`common.priority.${merge.priority}`),
                        names: merge.names.join(", "),
                      })}
                    </li>
                  ))}
                </ul>
              )}
            </Section>
          )}

          {(pointsCandidates.length > 0 || startDateCandidates.length > 0) && (
            <Section title={t("imports.jira.map.fields")} level={3}>
              <div className="grid min-w-0 grid-cols-1 gap-4">
                {pointsCandidates.length > 0 && (
                  <SelectField
                    label={t("imports.jira.map.pointsField")}
                    value={pointsField}
                    onChange={(value) => {
                      setPointsField(value);
                      mark();
                    }}
                    options={[
                      { value: "", label: t("imports.jira.map.leaveEmpty") },
                      ...pointsCandidates.map((cand) => ({
                        value: cand.id,
                        label: `${cand.name} (${cand.id})`,
                      })),
                    ]}
                  />
                )}
                {startDateCandidates.length > 0 && (
                  <SelectField
                    label={t("imports.jira.map.startDateField")}
                    value={startDateField}
                    onChange={(value) => {
                      setStartDateField(value);
                      mark();
                    }}
                    options={[
                      { value: "", label: t("imports.jira.map.leaveEmpty") },
                      ...startDateCandidates.map((cand) => ({
                        value: cand.id,
                        label: `${cand.name} (${cand.id})`,
                      })),
                    ]}
                  />
                )}
              </div>
            </Section>
          )}

          {dryRun.custom_fields.length > 0 && (
            <Section title={t("imports.jira.map.customFields")} level={3}>
              <ul className="divide-y border-y">
                {dryRun.custom_fields.map((field) => (
                  <li
                    key={field.id}
                    className="flex min-w-0 flex-wrap items-center justify-between gap-2 py-2 text-sm"
                  >
                    <span className="min-w-0 break-words">{field.name}</span>
                    <Badge variant={field.mode === "unsupported" ? "outline" : "secondary"}>
                      {t(`imports.jira.map.fieldMode.${field.mode}`)}
                    </Badge>
                  </li>
                ))}
              </ul>
            </Section>
          )}

          <CheckRow
            label={t("imports.jira.dryRun.includeHistory")}
            description={t("imports.jira.dryRun.includeHistoryHint")}
            checked={includeHistory}
            onChange={(next) => {
              setIncludeHistory(next);
              mark();
            }}
          />
        </div>
      </Section>

      <Section title={t("imports.jira.people.title")}>
        {manage && (
          <div className="grid grid-cols-1 gap-3 pb-2">
            <CheckRow
              label={t("imports.jira.dryRun.creditOthersTitle")}
              description={t("imports.jira.dryRun.creditOthersHint")}
              checked={creditOthers}
              onChange={(next) => {
                setCreditOthers(next);
                mark();
              }}
            />
            {creditOthers && (
              <p className="text-muted-foreground text-xs">
                {t("imports.jira.dryRun.addToProjectHint")}
              </p>
            )}
          </div>
        )}
        {dryRun.people.length === 0 ? (
          <p className="text-muted-foreground text-sm">{t("imports.jira.people.empty")}</p>
        ) : (
          <ul className="divide-y border-y">
            {dryRun.people.map((person) => (
              <PersonRow
                key={person.jira_key}
                person={person}
                manage={manage}
                creditOthers={creditOthers}
                accountId={account.id}
                draft={peopleDraft[person.jira_key] ?? { user_id: "", add_to_project: false }}
                members={humanMembers}
                memberRoleById={memberRoleById}
                onChange={(patch) => updatePerson(person.jira_key, patch)}
              />
            ))}
          </ul>
        )}
      </Section>

      {manage && (
        <Section title={t("imports.jira.dryRun.outsideSection")} level={3}>
          <CheckRow
            label={t("imports.jira.dryRun.outsideTitle")}
            description={t("imports.jira.dryRun.outsideHint")}
            checked={onlyOwnPeople}
            onChange={(next) => {
              setOnlyOwnPeople(next);
              mark();
            }}
          />
        </Section>
      )}

      <div className="grid grid-cols-1 gap-3">
        {dirty && (
          <p className="text-muted-foreground text-sm">{t("imports.jira.dryRun.unsaved")}</p>
        )}
        <FormError
          error={saveMapping.error ?? startImport.error}
          messages={jiraErrorMessages(saveMapping.error ?? startImport.error)}
        />
        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant="outline"
            pending={saveMapping.isPending}
            disabled={saveMapping.isPending || startImport.isPending}
            onClick={handleSaveMapping}
          >
            {t("imports.jira.dryRun.saveMapping")}
          </Button>
          <Button
            pending={startImport.isPending}
            disabled={
              startImport.isPending ||
              saveMapping.isPending ||
              !hasToken ||
              (!dryRun.ready_to_start && !dirty)
            }
            onClick={handleStart}
          >
            {t("imports.jira.dryRun.start")}
          </Button>
          <Actions>
            <Button variant="outline" size="sm" onClick={onDelete}>
              <Trash2 aria-hidden="true" />
              {t("imports.jira.deleteRun")}
            </Button>
          </Actions>
        </div>
      </div>
    </div>
  );
}

function PersonRow({
  person,
  manage,
  creditOthers,
  accountId,
  draft,
  members,
  memberRoleById,
  onChange,
}: {
  person: JiraDryRunPerson;
  manage: boolean;
  creditOthers: boolean;
  accountId: string;
  draft: JiraPersonChoice;
  members: { user: { id: string; name: string }; role: string }[];
  memberRoleById: Map<string, string>;
  onChange: (patch: Partial<JiraPersonChoice>) => void;
}) {
  const addId = useId();
  const selfId = useId();
  const isSelf = draft.user_id === accountId;
  const canClaimSelf = !person.proposed_user_id || person.proposed_user_id === accountId || isSelf;
  const emailNote =
    person.email ||
    (person.email_state === "masked"
      ? t("imports.jira.people.emailMasked")
      : person.email_state === "missing"
        ? t("imports.jira.people.emailMissing")
        : "");
  const isViewer = draft.user_id ? memberRoleById.get(draft.user_id) === "viewer" : false;
  const showManagerControls = manage && creditOthers;

  return (
    <li className="grid min-w-0 grid-cols-1 gap-3 py-3 @xl:grid-cols-[minmax(0,1fr)_16rem] @xl:items-center">
      <div className="min-w-0">
        <div className="truncate font-medium text-sm">{person.display_name || person.jira_key}</div>
        <div className="break-words text-muted-foreground text-xs tabular-nums">
          {[
            emailNote,
            t("imports.jira.people.counts", {
              issues: person.issue_count,
              comments: person.comment_count,
              worklogs: person.worklog_count,
            }),
            showManagerControls
              ? matchReasonText(person.match_reason)
              : isSelf
                ? person.proposed_user_id === accountId
                  ? t("imports.jira.people.reason.own_account")
                  : t("imports.jira.people.reason.manual")
                : t("imports.jira.people.reason.unmatched"),
          ]
            .filter(Boolean)
            .join(" · ")}
        </div>
      </div>
      {!showManagerControls && canClaimSelf && (
        <div className="flex items-center gap-2 @xl:justify-end">
          <Checkbox
            id={selfId}
            checked={isSelf}
            onCheckedChange={(checked) =>
              onChange({
                user_id: checked === true ? accountId : "",
                add_to_project: false,
              })
            }
          />
          <label htmlFor={selfId} className="text-xs">
            {t("imports.jira.people.thisIsMe")}
          </label>
        </div>
      )}
      {showManagerControls && (
        <div className="grid min-w-0 grid-cols-1 gap-2">
          <Choice<string>
            label={t("imports.jira.people.accountFor", {
              name: person.display_name || person.jira_key,
            })}
            value={draft.user_id}
            onChange={(value) =>
              onChange({
                user_id: value,
                add_to_project:
                  value && memberRoleById.get(value) !== "viewer" ? draft.add_to_project : false,
              })
            }
            options={[
              { value: "", label: t("imports.jira.people.keepAsText") },
              ...members.map((m) => ({ value: m.user.id, label: m.user.name })),
            ]}
            className="w-full"
          />
          {draft.user_id && (
            <div className="flex items-start gap-2">
              <Checkbox
                id={addId}
                checked={!isViewer && draft.add_to_project}
                disabled={isViewer}
                onCheckedChange={(checked) => onChange({ add_to_project: checked === true })}
                className="mt-0.5"
              />
              <label htmlFor={addId} className="min-w-0 text-xs">
                {t("imports.jira.dryRun.addToProjectLabel")}
                {isViewer && (
                  <span className="block text-muted-foreground">
                    {t("imports.jira.dryRun.addToProjectViewer")}
                  </span>
                )}
              </label>
            </div>
          )}
        </div>
      )}
    </li>
  );
}
