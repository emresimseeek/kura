import { useQueryClient } from "@tanstack/react-query";
import {
  AlertTriangle,
  ArrowDown,
  ArrowUp,
  Check,
  ChevronsUpDown,
  Play,
  Plus,
  Repeat,
  Trash2,
  X,
} from "lucide-react";
import { type FormEvent, type ReactNode, useEffect, useMemo, useState } from "react";
import {
  automationQuery,
  useCreateAutomation,
  useTryAutomation,
  useUpdateAutomation,
} from "@/api/automations";
import { ApiError } from "@/api/client";
import { useLabels } from "@/api/labels";
import { useFindUser, useMembers } from "@/api/members";
import { useReleases, useSprints } from "@/api/planning";
import type {
  Automation,
  AutomationAction,
  AutomationActionKind,
  AutomationInput,
  AutomationTrial,
  AutomationTrigger,
  AutomationTriggerBy,
  AutomationTriggerOn,
  IssueLinkKind,
  Label,
} from "@/api/types";
import { Choice } from "@/components/choice";
import { DatePicker } from "@/components/date-picker";
import { FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { LabelBadge } from "@/components/label-badge";
import { RelativeTime } from "@/components/relative-time";
import { TextAreaField, TextField } from "@/components/text-field";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from "@/components/ui/command";
import { DialogBody, DialogClose, DialogFooter } from "@/components/ui/dialog";
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { UserPicker } from "@/components/user-picker";
import { IssuePicker } from "@/features/issues";
import { RepeatPicker, repeatText } from "@/features/issues/detail/repeat";
import {
  categories,
  priorities,
  splitNegation,
  withNegation,
} from "@/features/issues/filter-values";
import { useProject, useWorkspace } from "@/features/shell";
import { t, translateDetail } from "@/i18n";
import { errorMessage, markErrorShown } from "@/lib/errors";
import { formatDateTime } from "@/lib/format";
import { personName } from "@/lib/person";
import { cn } from "@/lib/utils";
import { CheckRow, SelectField, SwitchRow } from "../components/form";

const triggerOns: readonly AutomationTriggerOn[] = [
  "issue.created",
  "issue.changed",
  "issue.resolved",
  "issue.reopened",
  "comment.created",
  "issue.overdue",
  "pull.merged",
  "pull.failed",
  "release.released",
  "schedule",
];

/** Only these have somebody who did it. The others Kura sees by itself. */
const knowsAuthor = new Set<AutomationTriggerOn>([
  "issue.created",
  "issue.changed",
  "issue.resolved",
  "issue.reopened",
  "comment.created",
]);

const standardFields = [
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
] as const;

/** The history keeps no values of these that could be compared. */
const incomparable = new Set<string>(["title", "description", "links"]);

const actionKinds: readonly AutomationActionKind[] = [
  "set",
  "comment",
  "create_issue",
  "link",
  "notify",
  "start_agent",
];

const linkKinds: readonly IssueLinkKind[] = [
  "blocks",
  "blocked_by",
  "relates",
  "duplicates",
  "duplicated_by",
];

const editableConditionKeys = [
  "status_id",
  "category",
  "type_id",
  "priority",
  "label_id",
  "assignee_id",
] as const;

type EditableConditionKey = (typeof editableConditionKeys)[number];

const editableConditionSet = new Set<string>(editableConditionKeys);
const maxActions = 10;

type PickerUser = Parameters<typeof personName>[0] & { id: string };

interface PickerOption {
  value: string;
  label: string;
}

function defaultAction(kind: AutomationActionKind): AutomationAction {
  switch (kind) {
    case "set":
      return { do: "set" };
    case "comment":
      return { do: "comment", text: "" };
    case "create_issue":
      return { do: "create_issue", title: "" };
    case "link":
      return { do: "link", kind: "relates", issue_id: "" };
    case "notify":
      return { do: "notify", to: ["managers"], text: "" };
    case "start_agent":
      return { do: "start_agent", agent_id: "assignee" };
  }
}

function parseList(raw: string): string[] {
  return raw
    .split(/(?<!\\),/)
    .map((item) => item.replaceAll("\\,", ",").trim())
    .filter(Boolean);
}

function formatList(items: string[]): string {
  return items.map((item) => item.replaceAll(",", "\\,")).join(",");
}

function splitConditions(source: Record<string, string>) {
  const known: Partial<Record<EditableConditionKey, string>> = {};
  const other: [string, string][] = [];
  for (const [key, value] of Object.entries(source)) {
    if (editableConditionSet.has(key)) {
      known[key as EditableConditionKey] = value;
    } else if (value !== "") {
      other.push([key, value]);
    }
  }
  return { known, other };
}

function cleanAction(action: AutomationAction): AutomationAction {
  switch (action.do) {
    case "set": {
      const next: Extract<AutomationAction, { do: "set" }> = { do: "set" };
      if (action.status_id) next.status_id = action.status_id;
      if (action.type_id) next.type_id = action.type_id;
      if (action.priority) next.priority = action.priority;
      if (action.assignee_id) next.assignee_id = action.assignee_id;
      if (action.sprint_id) next.sprint_id = action.sprint_id;
      if (action.add_label_ids && action.add_label_ids.length > 0) {
        next.add_label_ids = action.add_label_ids;
      }
      if (action.remove_label_ids && action.remove_label_ids.length > 0) {
        next.remove_label_ids = action.remove_label_ids;
      }
      if (action.due_in_days !== undefined && Number.isFinite(action.due_in_days)) {
        next.due_in_days = action.due_in_days;
      }
      return next;
    }
    case "create_issue": {
      const next: Extract<AutomationAction, { do: "create_issue" }> = {
        do: "create_issue",
        title: action.title.trim(),
      };
      if (action.description?.trim()) next.description = action.description;
      if (action.child) next.child = true;
      if (action.status_id) next.status_id = action.status_id;
      if (action.type_id) next.type_id = action.type_id;
      if (action.priority) next.priority = action.priority;
      if (action.assignee_id) next.assignee_id = action.assignee_id;
      if (action.sprint_id) next.sprint_id = action.sprint_id;
      if (action.add_label_ids && action.add_label_ids.length > 0) {
        next.add_label_ids = action.add_label_ids;
      }
      if (action.due_in_days !== undefined && Number.isFinite(action.due_in_days)) {
        next.due_in_days = action.due_in_days;
      }
      return next;
    }
    case "comment":
      return { do: "comment", text: action.text };
    case "link":
      return { do: "link", kind: action.kind, issue_id: action.issue_id.trim() };
    case "notify":
      return { do: "notify", to: action.to, text: action.text };
    case "start_agent":
      return {
        do: "start_agent",
        agent_id: action.agent_id,
        ...(action.text?.trim() ? { text: action.text } : {}),
      };
  }
}

export function AutomationRuleForm({
  rule,
  onDone,
  onReplaceRule,
}: {
  rule: Automation | null;
  onDone: () => void;
  onReplaceRule: (updated: Automation) => void;
}) {
  const project = useProject();
  const workspace = useWorkspace();
  const queryClient = useQueryClient();
  const create = useCreateAutomation(project.id);
  const update = useUpdateAutomation(project.id);
  const trial = useTryAutomation(project.id);

  const labels = useLabels(workspace.id).data ?? [];
  const sprints = useSprints(project.id).data ?? [];
  const releases = useReleases(project.id).data ?? [];
  const members = useMembers(workspace.id).data ?? [];

  const users = useMemo(() => members.map((m) => m.user), [members]);
  const agents = useMemo(() => users.filter((u) => u.kind === "agent"), [users]);
  const people = useMemo(() => users.filter((u) => u.kind !== "agent"), [users]);

  const initialCond = useMemo(() => splitConditions(rule?.condition ?? {}), [rule]);
  const [name, setName] = useState(rule?.name ?? "");
  const [enabled, setEnabled] = useState(rule?.enabled ?? false);
  const [trigger, setTrigger] = useState<AutomationTrigger>(
    rule?.trigger ?? { on: "issue.created" },
  );
  const [knownCond, setKnownCond] = useState<Partial<Record<EditableConditionKey, string>>>(
    initialCond.known,
  );
  const [otherCond, setOtherCond] = useState<[string, string][]>(initialCond.other);
  const [actions, setActions] = useState<AutomationAction[]>(
    rule?.actions.length ? rule.actions : [{ do: "comment", text: "" }],
  );
  const [afterRules, setAfterRules] = useState(rule?.after_rules ?? false);
  const [maxPerHour, setMaxPerHour] = useState(String(rule?.max_per_hour ?? 60));
  const [trialResult, setTrialResult] = useState<AutomationTrial | null>(null);
  const [conflict, setConflict] = useState(false);
  const [reloading, setReloading] = useState(false);

  const saveError = rule ? update.error : create.error;
  const saving = rule ? update.isPending : create.isPending;

  const statusOptions = useMemo<PickerOption[]>(
    () => project.statuses.map((s) => ({ value: s.id, label: s.name })),
    [project.statuses],
  );
  const typeOptions = useMemo<PickerOption[]>(
    () => project.types.map((it) => ({ value: it.id, label: it.name })),
    [project.types],
  );
  const labelOptions = useMemo<PickerOption[]>(
    () => labels.map((l) => ({ value: l.id, label: l.name })),
    [labels],
  );
  const sprintOptions = useMemo<PickerOption[]>(
    () => sprints.map((s) => ({ value: s.id, label: s.name })),
    [sprints],
  );
  const releaseOptions = useMemo<PickerOption[]>(
    () => releases.map((r) => ({ value: r.id, label: r.name })),
    [releases],
  );
  const userOptions = useMemo<PickerOption[]>(
    () => users.map((u) => ({ value: u.id, label: personName(u) })),
    [users],
  );
  const priorityOptions = useMemo<PickerOption[]>(
    () => priorities.map((p) => ({ value: p, label: t(`common.priority.${p}`) })),
    [],
  );
  const categoryOptions = useMemo<PickerOption[]>(
    () => categories.map((c) => ({ value: c, label: t(`common.category.${c}`) })),
    [],
  );

  const conditionOptionsFor = (key: EditableConditionKey): PickerOption[] => {
    switch (key) {
      case "status_id":
        return statusOptions;
      case "category":
        return categoryOptions;
      case "type_id":
        return typeOptions;
      case "priority":
        return priorityOptions;
      case "label_id":
        return labelOptions;
      case "assignee_id":
        return [
          { value: "me", label: t("settings.automations.condition.me") },
          { value: "none", label: t("settings.automations.condition.unassigned") },
          ...userOptions,
        ];
    }
  };

  const triggerValueOptions = (field: string | undefined): PickerOption[] | null => {
    switch (field) {
      case "status_id":
        return [
          { value: "none", label: t("settings.automations.condition.none") },
          ...statusOptions,
        ];
      case "type_id":
        return [{ value: "none", label: t("settings.automations.condition.none") }, ...typeOptions];
      case "priority":
        return priorityOptions;
      case "assignee_id":
        return [
          { value: "none", label: t("settings.automations.condition.unassigned") },
          ...userOptions,
        ];
      case "sprint_id":
        return [
          { value: "none", label: t("settings.automations.condition.none") },
          ...sprintOptions,
        ];
      case "label_ids":
        return labelOptions;
      case "release_ids":
        return releaseOptions;
      default:
        return null;
    }
  };

  const buildPayload = (): AutomationInput => {
    const condition: Record<string, string> = {};
    for (const [key, value] of otherCond) {
      if (value !== "") condition[key] = value;
    }
    for (const key of editableConditionKeys) {
      const value = knownCond[key];
      if (value) condition[key] = value;
    }

    const cleanTrigger: AutomationTrigger = { on: trigger.on };
    if (trigger.on === "schedule") {
      if (trigger.every?.trim()) cleanTrigger.every = trigger.every.trim();
      if (trigger.time?.trim()) cleanTrigger.time = trigger.time.trim();
      if (trigger.date?.trim()) cleanTrigger.date = trigger.date.trim();
    } else {
      if (knowsAuthor.has(trigger.on) && trigger.by) {
        cleanTrigger.by = trigger.by;
      }
      if (trigger.on === "issue.changed" && trigger.field) {
        cleanTrigger.field = trigger.field;
        if (trigger.from && trigger.from.length > 0) cleanTrigger.from = trigger.from;
        if (trigger.to && trigger.to.length > 0) cleanTrigger.to = trigger.to;
      }
    }

    const maxNum = Math.max(1, Math.min(500, Math.round(Number(maxPerHour) || 60)));

    return {
      name: name.trim(),
      enabled,
      trigger: cleanTrigger,
      condition,
      actions: actions.map(cleanAction),
      after_rules: afterRules,
      max_per_hour: maxNum,
      ...(rule ? { revision: rule.revision } : {}),
    };
  };

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault();
    setConflict(false);
    const payload = buildPayload();
    try {
      if (rule) {
        await update.mutateAsync({ id: rule.id, input: payload });
      } else {
        await create.mutateAsync(payload);
      }
      onDone();
    } catch (err) {
      if (err instanceof ApiError && err.code === "stale") {
        setConflict(true);
      }
    }
  };

  const handleTry = async () => {
    setTrialResult(null);
    const payload = buildPayload();
    try {
      const result = await trial.mutateAsync({
        ...(rule ? { automation_id: rule.id } : {}),
        name: payload.name,
        enabled: payload.enabled,
        trigger: payload.trigger,
        condition: payload.condition,
        actions: payload.actions,
        after_rules: payload.after_rules,
        max_per_hour: payload.max_per_hour,
      });
      setTrialResult(result);
    } catch {
      // Error is shown below via trial.error.
    }
  };

  const handleReload = async () => {
    if (!rule) return;
    setReloading(true);
    try {
      const fresh = await queryClient.fetchQuery({
        ...automationQuery(project.id, rule.id),
        staleTime: 0,
      });
      onReplaceRule(fresh);
    } finally {
      setReloading(false);
    }
  };

  const hasCondition =
    editableConditionKeys.some((k) => Boolean(knownCond[k])) || otherCond.length > 0;
  const noIssueTrigger =
    trigger.on === "release.released" || (trigger.on === "schedule" && !hasCondition);

  const fieldOptions = [
    { value: "", label: t("settings.automations.field.any") },
    ...standardFields.map((f) => ({
      value: f,
      label: t(`settings.automations.field.${f}` as "settings.automations.field.status_id"),
    })),
    ...project.fields.map((f) => ({ value: `field:${f.id}`, label: f.name })),
  ];

  const isListTriggerField = trigger.field === "label_ids" || trigger.field === "release_ids";
  const valueOpts = trigger.on === "issue.changed" ? triggerValueOptions(trigger.field) : null;

  const moveAction = (index: number, delta: -1 | 1) => {
    const next = [...actions];
    const target = index + delta;
    if (target < 0 || target >= next.length) return;
    const item = next[index];
    next[index] = next[target] as AutomationAction;
    next[target] = item as AutomationAction;
    setActions(next);
  };

  const updateAction = (index: number, nextAction: AutomationAction) => {
    setActions(actions.map((item, i) => (i === index ? nextAction : item)));
  };

  const removeAction = (index: number) => {
    setActions(actions.filter((_, i) => i !== index));
  };

  return (
    <form onSubmit={(e) => void handleSubmit(e)} className="contents">
      <DialogBody>
        {conflict && (
          <Alert className="border-[var(--tag-amber)]/50">
            <AlertTriangle aria-hidden="true" className="text-[var(--tag-amber)]" />
            <AlertDescription className="flex flex-wrap items-center justify-between gap-2">
              <span>{t("settings.automations.conflict")}</span>
              <Button
                type="button"
                variant="outline"
                size="sm"
                pending={reloading}
                onClick={() => void handleReload()}
              >
                {t("settings.automations.reload")}
              </Button>
            </AlertDescription>
          </Alert>
        )}

        <TextField
          label={t("settings.automations.name")}
          placeholder={t("settings.automations.namePlaceholder")}
          required
          maxLength={80}
          value={name}
          onChange={(e) => setName(e.target.value)}
        />

        <SwitchRow
          label={t("settings.automations.enabled")}
          checked={enabled}
          onChange={setEnabled}
        />

        <fieldset className="grid gap-3 rounded-lg border p-3">
          <legend className="px-1 font-medium text-xs">{t("settings.automations.trigger")}</legend>
          <SelectField
            label={t("settings.automations.event")}
            value={trigger.on}
            options={triggerOns.map((on) => ({
              value: on,
              label: t(
                `settings.automations.trigger.${on}` as "settings.automations.trigger.issue.created",
              ),
            }))}
            onChange={(on) =>
              setTrigger((prev) => ({
                on: on as AutomationTriggerOn,
                ...(on === "schedule"
                  ? { every: prev.every ?? "1d", time: prev.time ?? "09:00", date: prev.date }
                  : { by: prev.by }),
              }))
            }
          />

          {trigger.on === "issue.changed" && (
            <>
              <SelectField
                label={t("settings.automations.field")}
                value={trigger.field ?? ""}
                options={fieldOptions}
                onChange={(field) =>
                  setTrigger({
                    ...trigger,
                    field: field || undefined,
                    from: undefined,
                    to: undefined,
                  })
                }
              />
              {trigger.field && (
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  {incomparable.has(trigger.field) ? null : valueOpts ? (
                    <>
                      <MultiValueField
                        label={t(
                          isListTriggerField
                            ? "settings.automations.fromRemoved"
                            : "settings.automations.from",
                        )}
                        options={valueOpts}
                        values={trigger.from ?? []}
                        onChange={(from) =>
                          setTrigger({ ...trigger, from: from.length > 0 ? from : undefined })
                        }
                      />
                      <MultiValueField
                        label={t(
                          isListTriggerField
                            ? "settings.automations.toAdded"
                            : "settings.automations.to",
                        )}
                        options={valueOpts}
                        values={trigger.to ?? []}
                        onChange={(to) =>
                          setTrigger({ ...trigger, to: to.length > 0 ? to : undefined })
                        }
                      />
                    </>
                  ) : (
                    <>
                      <ValuesField
                        key={`from:${trigger.field}`}
                        label={t("settings.automations.from")}
                        values={trigger.from ?? []}
                        onChange={(from) =>
                          setTrigger({ ...trigger, from: from.length > 0 ? from : undefined })
                        }
                      />
                      <ValuesField
                        key={`to:${trigger.field}`}
                        label={t("settings.automations.to")}
                        values={trigger.to ?? []}
                        onChange={(to) =>
                          setTrigger({ ...trigger, to: to.length > 0 ? to : undefined })
                        }
                      />
                    </>
                  )}
                </div>
              )}
            </>
          )}

          {trigger.on === "schedule" && (
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <Field>
                <FieldLabel>{t("settings.automations.every")}</FieldLabel>
                <RepeatPicker
                  value={trigger.every ?? null}
                  // A schedule without a rhythm does not exist, so stopping goes back to the daily one.
                  onChange={(every) => setTrigger({ ...trigger, every: every || "1d" })}
                  trigger={
                    <Button type="button" variant="outline" className="justify-start font-normal">
                      <Repeat aria-hidden="true" />
                      <span className="truncate">
                        {repeatText(trigger.every ?? null) ?? t("settings.automations.every")}
                      </span>
                    </Button>
                  }
                />
              </Field>
              <Field>
                <FieldLabel htmlFor="auto-schedule-time">
                  {t("settings.automations.time")}
                </FieldLabel>
                <Input
                  id="auto-schedule-time"
                  type="time"
                  value={trigger.time ?? ""}
                  onChange={(e) => setTrigger({ ...trigger, time: e.target.value || undefined })}
                />
                <FieldDescription>{t("settings.automations.timeHint")}</FieldDescription>
              </Field>
              <Field>
                <FieldLabel>{t("settings.automations.date")}</FieldLabel>
                <DatePicker
                  label={t("settings.automations.date")}
                  value={trigger.date ?? null}
                  onChange={(date) => setTrigger({ ...trigger, date: date ?? undefined })}
                />
              </Field>
            </div>
          )}

          {knowsAuthor.has(trigger.on) && (
            <SelectField
              label={t("settings.automations.by")}
              value={trigger.by ?? ""}
              options={[
                { value: "", label: t("settings.automations.by.any") },
                { value: "people", label: t("settings.automations.by.people") },
                { value: "agents", label: t("settings.automations.by.agents") },
              ]}
              onChange={(by) =>
                setTrigger({ ...trigger, by: (by || undefined) as AutomationTriggerBy | undefined })
              }
            />
          )}
        </fieldset>

        <fieldset className="grid gap-3 rounded-lg border p-3">
          <legend className="px-1 font-medium text-xs">
            {t("settings.automations.condition")}
          </legend>
          <p className="text-muted-foreground text-xs">
            {noIssueTrigger
              ? t("settings.automations.noIssueHint")
              : t("settings.automations.conditionHint")}
          </p>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            {editableConditionKeys.map((key) => {
              const raw = knownCond[key] ?? "";
              const { values, negated } = splitNegation(parseList(raw));
              const opts = conditionOptionsFor(key);
              const write = (nextValues: string[], nextNegated: boolean) => {
                setKnownCond((prev) => ({
                  ...prev,
                  [key]:
                    nextValues.length > 0
                      ? formatList(withNegation(nextValues, nextNegated))
                      : undefined,
                }));
              };
              return (
                <ConditionField
                  key={key}
                  label={t(
                    `settings.automations.condition.${key}` as "settings.automations.condition.status_id",
                  )}
                  options={opts}
                  values={values}
                  negated={negated}
                  onChange={write}
                />
              );
            })}
          </div>
          {otherCond.length > 0 && (
            <div className="grid gap-1.5 border-t pt-2.5">
              <p className="font-medium text-xs">{t("settings.automations.condition.other")}</p>
              <p className="text-muted-foreground text-xs">
                {t("settings.automations.condition.otherHint")}
              </p>
              <ul className="grid gap-1">
                {otherCond.map(([key, value]) => (
                  <li
                    key={key}
                    className="flex items-center justify-between gap-2 rounded-md border bg-muted/40 px-2.5 py-1.5 font-mono text-xs"
                  >
                    <span className="min-w-0 break-all">
                      {key}: {value}
                    </span>
                    <IconButton
                      label={t("settings.removeItem", { name: key })}
                      onClick={() => setOtherCond((prev) => prev.filter(([k]) => k !== key))}
                    >
                      <X aria-hidden="true" />
                    </IconButton>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </fieldset>

        <fieldset className="grid gap-3 rounded-lg border p-3">
          <legend className="px-1 font-medium text-xs">{t("settings.automations.actions")}</legend>
          <ol className="grid gap-3">
            {actions.map((action, index) => (
              // biome-ignore lint/suspicious/noArrayIndexKey: actions are ordered inline without stable IDs
              <li key={index} className="grid gap-3 rounded-md border p-3">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-muted-foreground text-xs tabular-nums">{index + 1}.</span>
                  <Choice
                    label={t("settings.automations.actions")}
                    className="min-w-0 flex-1 sm:max-w-52"
                    value={action.do}
                    options={actionKinds.map((kind) => ({
                      value: kind,
                      label: t(
                        `settings.automations.action.${kind}` as "settings.automations.action.set",
                      ),
                    }))}
                    onChange={(kind) => updateAction(index, defaultAction(kind))}
                  />
                  <div className="ml-auto flex shrink-0 items-center gap-0.5">
                    <IconButton
                      label={t("settings.automations.moveUp")}
                      disabled={index === 0}
                      onClick={() => moveAction(index, -1)}
                    >
                      <ArrowUp aria-hidden="true" />
                    </IconButton>
                    <IconButton
                      label={t("settings.automations.moveDown")}
                      disabled={index === actions.length - 1}
                      onClick={() => moveAction(index, 1)}
                    >
                      <ArrowDown aria-hidden="true" />
                    </IconButton>
                    <IconButton
                      label={t("settings.automations.removeAction")}
                      disabled={actions.length <= 1}
                      onClick={() => removeAction(index)}
                    >
                      <Trash2 aria-hidden="true" />
                    </IconButton>
                  </div>
                </div>
                <ActionEditor
                  action={action}
                  onChange={(next) => updateAction(index, next)}
                  statusOptions={statusOptions}
                  typeOptions={typeOptions}
                  labelOptions={labelOptions}
                  sprintOptions={sprintOptions}
                  labels={labels}
                  agents={agents}
                  people={people}
                />
              </li>
            ))}
          </ol>
          <div>
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={actions.length >= maxActions}
              onClick={() => setActions([...actions, defaultAction("comment")])}
            >
              <Plus aria-hidden="true" className="bar-icon" />
              {t("settings.automations.addAction")}
            </Button>
          </div>
        </fieldset>

        <div className="grid gap-3">
          <SwitchRow
            label={t("settings.automations.afterRules")}
            checked={afterRules}
            onChange={setAfterRules}
          />
          <TextField
            type="number"
            min={1}
            max={500}
            label={t("settings.automations.maxPerHour")}
            description={t("settings.automations.maxPerHourHint")}
            className="max-w-60 tabular-nums"
            value={maxPerHour}
            onChange={(e) => setMaxPerHour(e.target.value)}
          />
        </div>

        {(trial.error || trialResult) && (
          <div className="grid gap-2 rounded-lg border bg-muted/30 p-3">
            {trial.error && <RefusalError error={trial.error} />}
            {trialResult && (
              <>
                <div className="flex flex-wrap items-baseline justify-between gap-2">
                  <p className="font-medium text-sm">
                    {t("settings.automations.tryTitle", { days: trialResult.days })}
                  </p>
                  <p className="text-muted-foreground text-xs tabular-nums">
                    {t("settings.automations.tryCounts", {
                      matched: trialResult.matched,
                      runs: trialResult.runs,
                    })}
                  </p>
                </div>
                {trialResult.partly && (
                  <p className="text-[var(--tag-amber)] text-xs">
                    {t("settings.automations.tryPartly")}
                  </p>
                )}
                {trialResult.note && (
                  <p className="break-words text-muted-foreground text-xs">
                    {translateDetail(trialResult.note) ?? trialResult.note}
                  </p>
                )}
                {trialResult.issues.length === 0 ? (
                  <p className="text-muted-foreground text-xs">
                    {t("settings.automations.tryEmpty")}
                  </p>
                ) : (
                  <ul className="divide-y border-t">
                    {trialResult.issues.map((item) => (
                      <li
                        key={`${item.issue_id}-${item.at}`}
                        className="flex flex-wrap items-center gap-2 py-1.5 text-xs"
                      >
                        {/* In a tab of its own, or what is not saved yet would be gone. */}
                        <a
                          href={`/i/${encodeURIComponent(item.key)}`}
                          target="_blank"
                          rel="noreferrer"
                          className="min-w-0 flex-1 truncate text-left underline-offset-4 hover:underline"
                        >
                          <span className="mr-1.5 text-muted-foreground tabular-nums">
                            {item.key}
                          </span>
                          <span>{item.title}</span>
                        </a>
                        <span
                          title={formatDateTime(item.at)}
                          className="shrink-0 text-muted-foreground tabular-nums"
                        >
                          <RelativeTime value={item.at} />
                        </span>
                      </li>
                    ))}
                  </ul>
                )}
              </>
            )}
          </div>
        )}

        {saveError && !conflict && <RefusalError error={saveError} />}
      </DialogBody>

      <DialogFooter className="flex-wrap">
        <Button
          type="button"
          variant="outline"
          pending={trial.isPending}
          onClick={() => void handleTry()}
          className="sm:mr-auto"
        >
          <Play aria-hidden="true" className="size-3.5" />
          {t("settings.automations.try")}
        </Button>
        <DialogClose asChild>
          <Button type="button" variant="outline">
            {t("common.cancel")}
          </Button>
        </DialogClose>
        <Button type="submit" pending={saving} disabled={!name.trim() || actions.length === 0}>
          {rule ? t("settings.automations.save") : t("settings.automations.create")}
        </Button>
      </DialogFooter>
    </form>
  );
}

/** Shows the error once in the user's language, falling back to the raw detail if untranslated. */
function RefusalError({ error }: { error: unknown }) {
  useEffect(() => markErrorShown(error), [error]);
  if (!(error instanceof ApiError) || !error.detail || error.missing.length > 0) {
    return <FormError error={error} />;
  }
  const message = errorMessage(error);
  const detail = translateDetail(error.detail);
  if (detail) {
    return message.includes(detail) ? (
      <FormError error={error} />
    ) : (
      <FormError error={error} messages={{ [error.code]: detail }} />
    );
  }
  return (
    <div role="alert" className="grid gap-0.5 text-destructive text-sm">
      <p>{message}</p>
      <p className="text-muted-foreground text-xs">{error.detail}</p>
    </div>
  );
}

function ActionEditor({
  action,
  onChange,
  statusOptions,
  typeOptions,
  labelOptions,
  sprintOptions,
  labels,
  agents,
  people,
}: {
  action: AutomationAction;
  onChange: (next: AutomationAction) => void;
  statusOptions: PickerOption[];
  typeOptions: PickerOption[];
  labelOptions: PickerOption[];
  sprintOptions: PickerOption[];
  labels: Label[];
  agents: PickerUser[];
  people: PickerUser[];
}) {
  const workspace = useWorkspace();
  const project = useProject();
  const findUser = useFindUser(workspace.id);

  switch (action.do) {
    case "set":
      return (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <SelectField
            label={t("settings.automations.field.status_id")}
            value={action.status_id ?? ""}
            options={[{ value: "", label: t("settings.automations.set.keep") }, ...statusOptions]}
            onChange={(status_id) => onChange({ ...action, status_id: status_id || undefined })}
          />
          <SelectField
            label={t("settings.automations.field.type_id")}
            value={action.type_id ?? ""}
            options={[{ value: "", label: t("settings.automations.set.keep") }, ...typeOptions]}
            onChange={(type_id) => onChange({ ...action, type_id: type_id || undefined })}
          />
          <SelectField
            label={t("settings.automations.field.priority")}
            value={action.priority ?? ""}
            options={[
              { value: "", label: t("settings.automations.set.keep") },
              ...priorities.map((p) => ({ value: p, label: t(`common.priority.${p}`) })),
            ]}
            onChange={(priority) => onChange({ ...action, priority: priority || undefined })}
          />
          <SelectField
            label={t("settings.automations.field.sprint_id")}
            value={action.sprint_id ?? ""}
            options={[
              { value: "", label: t("settings.automations.set.keep") },
              { value: "none", label: t("settings.automations.condition.none") },
              ...sprintOptions,
            ]}
            onChange={(sprint_id) => onChange({ ...action, sprint_id: sprint_id || undefined })}
          />
          <SelectField
            label={t("settings.automations.field.assignee_id")}
            value={action.assignee_id ?? ""}
            // An agent gets an issue with the action that starts it.
            options={[
              { value: "", label: t("settings.automations.set.keep") },
              { value: "none", label: t("settings.automations.condition.unassigned") },
              ...people.map((u) => ({ value: u.id, label: personName(u) })),
            ]}
            onChange={(assignee_id) =>
              onChange({ ...action, assignee_id: assignee_id || undefined })
            }
          />
          <TextField
            type="number"
            label={t("settings.automations.set.dueInDays")}
            value={action.due_in_days === undefined ? "" : String(action.due_in_days)}
            onChange={(e) =>
              onChange({
                ...action,
                due_in_days: e.target.value === "" ? undefined : Number(e.target.value),
              })
            }
          />
          <MultiValueField
            label={t("settings.automations.set.addLabels")}
            options={labelOptions}
            values={action.add_label_ids ?? []}
            onChange={(add_label_ids) =>
              onChange({
                ...action,
                add_label_ids: add_label_ids.length > 0 ? add_label_ids : undefined,
              })
            }
          />
          <MultiValueField
            label={t("settings.automations.set.removeLabels")}
            options={labelOptions}
            values={action.remove_label_ids ?? []}
            onChange={(remove_label_ids) =>
              onChange({
                ...action,
                remove_label_ids: remove_label_ids.length > 0 ? remove_label_ids : undefined,
              })
            }
          />
        </div>
      );
    case "comment":
      return (
        <TextAreaField
          label={t("settings.automations.comment.text")}
          description={t("settings.automations.placeholdersHint", { vars: "{{key}}, {{date}}" })}
          required
          value={action.text}
          onChange={(e) => onChange({ ...action, text: e.target.value })}
        />
      );
    case "create_issue":
      return (
        <div className="grid gap-3">
          <TextField
            label={t("settings.automations.create.title")}
            description={t("settings.automations.placeholdersTitleHint", {
              vars: "{{key}}, {{date}}, {{title}}",
            })}
            required
            value={action.title}
            onChange={(e) => onChange({ ...action, title: e.target.value })}
          />
          <TextAreaField
            label={t("settings.automations.create.description")}
            description={t("settings.automations.placeholdersHint", { vars: "{{key}}, {{date}}" })}
            value={action.description ?? ""}
            onChange={(e) => onChange({ ...action, description: e.target.value || undefined })}
          />
          <CheckRow
            label={t("settings.automations.create.child")}
            checked={Boolean(action.child)}
            onChange={(child) => onChange({ ...action, child: child || undefined })}
          />
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <SelectField
              label={t("settings.automations.field.status_id")}
              value={action.status_id ?? ""}
              options={[
                { value: "", label: t("settings.automations.create.default") },
                ...statusOptions,
              ]}
              onChange={(status_id) => onChange({ ...action, status_id: status_id || undefined })}
            />
            <SelectField
              label={t("settings.automations.field.type_id")}
              value={action.type_id ?? ""}
              options={[
                { value: "", label: t("settings.automations.create.default") },
                ...typeOptions,
              ]}
              onChange={(type_id) => onChange({ ...action, type_id: type_id || undefined })}
            />
            <SelectField
              label={t("settings.automations.field.priority")}
              value={action.priority ?? ""}
              options={[
                { value: "", label: t("settings.automations.create.default") },
                ...priorities.map((p) => ({ value: p, label: t(`common.priority.${p}`) })),
              ]}
              onChange={(priority) => onChange({ ...action, priority: priority || undefined })}
            />
            <SelectField
              label={t("settings.automations.field.sprint_id")}
              value={action.sprint_id ?? ""}
              options={[
                { value: "", label: t("settings.automations.create.default") },
                ...sprintOptions,
              ]}
              onChange={(sprint_id) => onChange({ ...action, sprint_id: sprint_id || undefined })}
            />
            <Field>
              <FieldLabel>{t("settings.automations.field.assignee_id")}</FieldLabel>
              <UserPicker
                workspaceId={workspace.id}
                label={t("settings.automations.field.assignee_id")}
                value={action.assignee_id ?? null}
                onChange={(assignee_id) =>
                  onChange({ ...action, assignee_id: assignee_id ?? undefined })
                }
                className="w-full"
              />
            </Field>
            <TextField
              type="number"
              label={t("settings.automations.set.dueInDays")}
              value={action.due_in_days === undefined ? "" : String(action.due_in_days)}
              onChange={(e) =>
                onChange({
                  ...action,
                  due_in_days: e.target.value === "" ? undefined : Number(e.target.value),
                })
              }
            />
          </div>
          <MultiValueField
            label={t("settings.automations.set.addLabels")}
            options={labelOptions}
            values={action.add_label_ids ?? []}
            onChange={(add_label_ids) =>
              onChange({
                ...action,
                add_label_ids: add_label_ids.length > 0 ? add_label_ids : undefined,
              })
            }
          />
          {action.add_label_ids && action.add_label_ids.length > 0 && (
            <div className="flex flex-wrap gap-1.5">
              {action.add_label_ids.map((id) => {
                const found = labels.find((l) => l.id === id);
                return found ? (
                  <LabelBadge
                    key={id}
                    label={found}
                    onRemove={() =>
                      onChange({
                        ...action,
                        add_label_ids: action.add_label_ids?.filter((item) => item !== id),
                      })
                    }
                  />
                ) : null;
              })}
            </div>
          )}
        </div>
      );
    case "link":
      return (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <SelectField
            label={t("settings.automations.link.kind")}
            value={action.kind}
            options={linkKinds.map((kind) => ({
              value: kind,
              label: t(`issues.links.${kind}`),
            }))}
            onChange={(kind) => onChange({ ...action, kind: kind as IssueLinkKind })}
          />
          <Field>
            <FieldLabel>{t("settings.automations.link.issue")}</FieldLabel>
            <div className="flex gap-2">
              <Input
                value={action.issue_id}
                placeholder={`${project.key}-1`}
                onChange={(e) => onChange({ ...action, issue_id: e.target.value })}
                className="min-w-0 flex-1"
              />
              <IssuePicker
                label={t("settings.automations.link.choose")}
                query={{ project_id: [project.id] }}
                onSelect={(chosen) => {
                  if (chosen) onChange({ ...action, issue_id: chosen.key });
                }}
                trigger={
                  <Button type="button" variant="outline" size="sm" className="shrink-0">
                    {t("settings.automations.link.choose")}
                  </Button>
                }
              />
            </div>
          </Field>
        </div>
      );
    case "notify": {
      const specials: { value: string; label: string }[] = [
        { value: "assignee", label: t("settings.automations.notify.assignee") },
        { value: "reporter", label: t("settings.automations.notify.reporter") },
        { value: "managers", label: t("settings.automations.notify.managers") },
      ];
      const extraUsers = action.to.filter(
        (id) => id !== "assignee" && id !== "reporter" && id !== "managers",
      );
      const toggleTo = (value: string) => {
        const exists = action.to.includes(value);
        onChange({
          ...action,
          to: exists ? action.to.filter((item) => item !== value) : [...action.to, value],
        });
      };
      return (
        <div className="grid gap-3">
          <div className="grid gap-2">
            <span className="font-medium text-xs">{t("settings.automations.notify.to")}</span>
            <div className="flex flex-wrap gap-2">
              {specials.map((item) => (
                <Button
                  key={item.value}
                  type="button"
                  size="sm"
                  variant={action.to.includes(item.value) ? "default" : "outline"}
                  onClick={() => toggleTo(item.value)}
                >
                  {item.label}
                </Button>
              ))}
              <UserPicker
                workspaceId={workspace.id}
                label={t("settings.automations.notify.to")}
                value={null}
                allowNone={false}
                onChange={(userId) => {
                  if (userId && !action.to.includes(userId)) {
                    onChange({ ...action, to: [...action.to, userId] });
                  }
                }}
                trigger={
                  <Button type="button" variant="outline" size="sm">
                    <Plus aria-hidden="true" className="size-3.5" />
                    {t("settings.automations.notify.addPerson")}
                  </Button>
                }
              />
            </div>
            {extraUsers.length > 0 && (
              <div className="flex flex-wrap gap-1.5">
                {extraUsers.map((id) => {
                  const found = findUser(id);
                  const label = found ? personName(found) : id;
                  return (
                    <span
                      key={id}
                      className="inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-xs"
                    >
                      <span className="truncate">{label}</span>
                      <button
                        type="button"
                        aria-label={t("settings.removeItem", { name: label })}
                        onClick={() => toggleTo(id)}
                        className="rounded-sm hover:text-foreground"
                      >
                        <X aria-hidden="true" className="size-3" />
                      </button>
                    </span>
                  );
                })}
              </div>
            )}
          </div>
          <TextAreaField
            label={t("settings.automations.notify.text")}
            description={t("settings.automations.placeholdersHint", { vars: "{{key}}, {{date}}" })}
            required
            value={action.text}
            onChange={(e) => onChange({ ...action, text: e.target.value })}
          />
        </div>
      );
    }
    case "start_agent":
      return (
        <div className="grid gap-3">
          <SelectField
            label={t("settings.automations.agent.who")}
            value={action.agent_id}
            options={[
              { value: "assignee", label: t("settings.automations.agent.assignee") },
              ...agents.map((a) => ({ value: a.id, label: personName(a) })),
            ]}
            onChange={(agent_id) => onChange({ ...action, agent_id })}
          />
          <TextAreaField
            label={t("settings.automations.agent.text")}
            description={t("settings.automations.placeholdersHint", { vars: "{{key}}, {{date}}" })}
            value={action.text ?? ""}
            onChange={(e) => onChange({ ...action, text: e.target.value || undefined })}
          />
        </div>
      );
  }
}

/** Values that no list offers, with commas between them. The text stays as it is typed. */
function ValuesField({
  label,
  values,
  onChange,
}: {
  label: string;
  values: string[];
  onChange: (next: string[]) => void;
}) {
  const [text, setText] = useState(() =>
    values.map((value) => value.replaceAll(",", "\\,")).join(", "),
  );
  return (
    <TextField
      label={label}
      description={t("settings.automations.valuesHint")}
      value={text}
      onChange={(e) => {
        setText(e.target.value);
        onChange(parseList(e.target.value));
      }}
    />
  );
}

function MultiValueField({
  label,
  options,
  values,
  onChange,
  aside,
}: {
  label: string;
  options: PickerOption[];
  values: string[];
  onChange: (next: string[]) => void;
  /** Stands at the end of the line of the label. */
  aside?: ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const display =
    values.length === 0
      ? t("settings.automations.condition.any")
      : values.map((v) => options.find((o) => o.value === v)?.label ?? v).join(", ");

  const toggle = (value: string) => {
    const exists = values.includes(value);
    onChange(exists ? values.filter((item) => item !== value) : [...values, value]);
  };

  return (
    <Field>
      <div className="flex items-center justify-between gap-2">
        <FieldLabel>{label}</FieldLabel>
        {aside}
      </div>
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger asChild>
          <Button
            type="button"
            variant="outline"
            aria-label={`${label}: ${display}`}
            className={cn(
              "w-full justify-between font-normal",
              values.length === 0 && "text-muted-foreground",
            )}
          >
            <span className="truncate">{display}</span>
            <ChevronsUpDown aria-hidden="true" className="size-3.5 shrink-0 opacity-60" />
          </Button>
        </PopoverTrigger>
        <PopoverContent align="start" className="w-64 max-w-[calc(100vw-2rem)] p-0">
          <Command>
            <CommandInput placeholder={label} aria-label={label} />
            <CommandList>
              <CommandEmpty>{t("common.noResults")}</CommandEmpty>
              <CommandGroup>
                {options.map((opt) => {
                  const checked = values.includes(opt.value);
                  return (
                    <CommandItem
                      key={opt.value}
                      value={`${opt.label} ${opt.value}`}
                      onSelect={() => toggle(opt.value)}
                    >
                      <Check
                        aria-hidden="true"
                        className={cn("size-3.5 shrink-0", !checked && "opacity-0")}
                      />
                      <span className="truncate">{opt.label}</span>
                    </CommandItem>
                  );
                })}
              </CommandGroup>
            </CommandList>
          </Command>
        </PopoverContent>
      </Popover>
    </Field>
  );
}

function ConditionField({
  label,
  options,
  values,
  negated,
  onChange,
}: {
  label: string;
  options: PickerOption[];
  values: string[];
  negated: boolean;
  onChange: (nextValues: string[], nextNegated: boolean) => void;
}) {
  return (
    <MultiValueField
      label={label}
      options={options}
      values={values}
      onChange={(nextValues) => onChange(nextValues, nextValues.length > 0 ? negated : false)}
      aside={
        values.length > 0 && (
          <button
            type="button"
            aria-pressed={negated}
            onClick={() => onChange(values, !negated)}
            className={cn(
              "rounded px-1.5 text-xs leading-4 outline-none focus-visible:ring-2 focus-visible:ring-ring",
              negated
                ? "bg-muted font-medium text-foreground"
                : "text-muted-foreground hover:text-foreground",
            )}
          >
            {t("settings.automations.condition.not")}
          </button>
        )
      }
    />
  );
}
