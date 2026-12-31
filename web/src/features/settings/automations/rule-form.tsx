import { useQueryClient } from "@tanstack/react-query";
import { Link, useBlocker, useNavigate } from "@tanstack/react-router";
import {
  AlertTriangle,
  ArrowDown,
  ArrowUp,
  Check,
  ChevronDown,
  ChevronRight,
  ChevronsUpDown,
  History,
  Play,
  Plus,
  Repeat,
  Trash2,
  X,
} from "lucide-react";
import {
  type FormEvent,
  type ReactNode,
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from "react";
import { toast } from "sonner";
import { useAccount } from "@/api/account";
import {
  useCreateAutomation,
  useDeleteAutomation,
  useTryAutomation,
  useUpdateAutomation,
} from "@/api/automations";
import { ApiError, api } from "@/api/client";
import { useIssue } from "@/api/issues";
import { keys } from "@/api/keys";
import { useLabels } from "@/api/labels";
import { useFindUser, useMembers, useWorkspaceAgents } from "@/api/members";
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
  CustomField,
  IssueLinkKind,
  Label,
  MemberUser,
  Priority,
} from "@/api/types";
import { Choice } from "@/components/choice";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { DatePicker } from "@/components/date-picker";
import { FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { LabelBadge } from "@/components/label-badge";
import { Column, ScrollArea, SplitPage, ViewLine } from "@/components/layout";
import { RelativeTime } from "@/components/relative-time";
import { TextAreaField, TextField } from "@/components/text-field";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from "@/components/ui/command";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { MultiUserPicker, UserPicker } from "@/components/user-picker";
import { type IssueChoice, IssuePicker } from "@/features/issues";
import { RepeatPicker, repeatText } from "@/features/issues/detail/repeat";
import {
  agentStates,
  categories,
  priorities,
  splitNegation,
  withNegation,
} from "@/features/issues/filter-values";
import { useProject, useWorkspace } from "@/features/shell";
import { t, translateDetail } from "@/i18n";
import { useUnsaved } from "@/lib/drafts";
import { errorMessage, markErrorShown } from "@/lib/errors";
import {
  formatDateTime,
  formatDateTimeInZone,
  formatDay,
  formatNumber,
  formatRelative,
} from "@/lib/format";
import { isProgramAgent, personName } from "@/lib/person";
import { cn } from "@/lib/utils";
import { CheckRow, SelectField, SwitchRow } from "../components/form";
import { SettingsPage } from "../settings-page";
import { ConflictBanner, ConflictCompareDialog, type ConflictState } from "./conflict";
import { activeExampleMissingBanner, type ResolvedAutomationExample } from "./examples";
import { RunsList } from "./runs-list";
import {
  type AutomationLookup,
  summarizeAction,
  summarizeAutomation,
  summarizeValue,
} from "./summary";

const wideWidth = 896;

const triggerOns: readonly AutomationTriggerOn[] = [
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
];

const pullAuthorPattern = /^[A-Za-z0-9][A-Za-z0-9_-]{0,99}(?:\[bot\])?$/i;

function isValidPullAuthor(raw: string): boolean {
  const trimmed = raw.trim();
  if (!trimmed || trimmed.length > 100) return false;
  return pullAuthorPattern.test(trimmed);
}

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

const noIssueActionKinds: readonly AutomationActionKind[] = ["create_issue", "notify"];
const noIssueActionSet = new Set<AutomationActionKind>(noIssueActionKinds);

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
const defaultMaxPerHour = 60;
const maxRunsPerHour = 500;
const maxDueInDays = 3650;
const maxNameLength = 80;
const maxRuleTextBytes = 4000;
const maxRuleValues = 50;
const integerPattern = /^-?\d+$/;
const timePattern = /^([01]\d|2[0-3]):[0-5]\d$/;
const textEncoder = new TextEncoder();

function textBytes(value: string): number {
  return textEncoder.encode(value).length;
}

function parseStrictInteger(raw: string): number | null {
  const trimmed = raw.trim();
  if (!integerPattern.test(trimmed)) return null;
  const parsed = Number(trimmed);
  return Number.isSafeInteger(parsed) ? parsed : null;
}

function triggerHasIssue(triggerOn: AutomationTriggerOn, condCount: number): boolean {
  return (
    triggerOn !== "release.released" &&
    triggerOn !== "pull.opened" &&
    (triggerOn !== "schedule" || condCount > 0)
  );
}

type PickerUser = Parameters<typeof personName>[0] & { id: string };

interface PickerOption {
  value: string;
  label: string;
}

type ActionKindDrafts = Partial<{
  [K in AutomationActionKind]: Extract<AutomationAction, { do: K }>;
}>;

type DueTextMap = Partial<Record<"set" | "create_issue", string>>;

interface ActionEntry {
  uid: string;
  action: AutomationAction;
  drafts: ActionKindDrafts;
  dueText: DueTextMap;
}

interface RemovedAction {
  entry: ActionEntry;
  index: number;
  wasOpen: boolean;
}

interface RemovedCondition {
  key: string;
  value: string;
  index: number;
}

const hourOptions: readonly PickerOption[] = Array.from({ length: 24 }, (_, hour) => {
  const value = String(hour).padStart(2, "0");
  return { value, label: value };
});

const minuteOptions: readonly PickerOption[] = Array.from({ length: 60 }, (_, minute) => {
  const value = String(minute).padStart(2, "0");
  return { value, label: value };
});

const isoDayPattern = /^\d{4}-\d{2}-\d{2}$/;
const plainDecimalPattern = /^-?\d+(?:[.,]\d+)?$/;
const ambiguousThousandsPattern = /^-?[1-9]\d{0,2}[.,]\d{3}$/;
const agentStateSet = new Set<string>(agentStates);

type DecimalParseResult =
  | { ok: true; value: string }
  | { ok: false; reason: "invalid" | "ambiguous" };

function parsePlainDecimal(raw: string): DecimalParseResult {
  const trimmed = raw.trim();
  if (!trimmed || !plainDecimalPattern.test(trimmed)) {
    return { ok: false, reason: "invalid" };
  }
  if (ambiguousThousandsPattern.test(trimmed)) {
    return { ok: false, reason: "ambiguous" };
  }
  const parsed = Number(trimmed.replace(",", "."));
  if (!Number.isFinite(parsed)) {
    return { ok: false, reason: "invalid" };
  }
  return { ok: true, value: String(parsed === 0 ? 0 : parsed) };
}

function mergePendingNumber(
  values: readonly string[] | undefined,
  draft: string,
): string[] | undefined {
  const base = values ? [...values] : [];
  const trimmed = draft.trim();
  if (!trimmed) return base.length > 0 ? base : undefined;
  const parsed = parsePlainDecimal(trimmed);
  if (parsed.ok && !base.includes(parsed.value)) base.push(parsed.value);
  return base.length > 0 ? base : undefined;
}

function decimalErrorText(reason: "invalid" | "ambiguous"): string {
  return t(
    reason === "ambiguous"
      ? "settings.automations.value.numberAmbiguous"
      : "settings.automations.value.numberInvalid",
  );
}

function describeStoredConditionKey(
  key: string,
  fields: readonly CustomField[],
): {
  label: string;
  isUnknown: boolean;
  prefix: "field" | "field_from" | "field_to" | "field_empty" | "standard" | "unknown";
  customField?: CustomField;
} {
  const dot = key.indexOf(".");
  if (dot > 0) {
    const prefix = key.slice(0, dot);
    const id = key.slice(dot + 1);
    if (
      prefix === "field" ||
      prefix === "field_from" ||
      prefix === "field_to" ||
      prefix === "field_empty"
    ) {
      const customField = fields.find((f) => f.id === id);
      if (customField) {
        if (prefix === "field_from") {
          const bound =
            customField.type === "number" ? t("issues.filter.atLeast") : t("issues.filter.from");
          return {
            label: `${customField.name} (${bound})`,
            isUnknown: false,
            prefix,
            customField,
          };
        }
        if (prefix === "field_to") {
          const bound =
            customField.type === "number" ? t("issues.filter.atMost") : t("issues.filter.to");
          return {
            label: `${customField.name} (${bound})`,
            isUnknown: false,
            prefix,
            customField,
          };
        }
        return { label: customField.name, isUnknown: false, prefix, customField };
      }
      return { label: key, isUnknown: true, prefix };
    }
  }
  switch (key) {
    case "q":
      return { label: t("common.search"), isUnknown: false, prefix: "standard" };
    case "sprint_id":
      return { label: t("issues.field.sprint"), isUnknown: false, prefix: "standard" };
    case "release_id":
      return { label: t("issues.field.releases"), isUnknown: false, prefix: "standard" };
    case "reporter_id":
      return { label: t("issues.field.reporter"), isUnknown: false, prefix: "standard" };
    case "parent_id":
      return { label: t("issues.field.parent"), isUnknown: false, prefix: "standard" };
    case "due_from":
      return {
        label: `${t("issues.field.due")} (${t("issues.filter.from")})`,
        isUnknown: false,
        prefix: "standard",
      };
    case "due_to":
      return {
        label: `${t("issues.field.due")} (${t("issues.filter.to")})`,
        isUnknown: false,
        prefix: "standard",
      };
    case "due_date":
      return { label: t("issues.field.due"), isUnknown: false, prefix: "standard" };
    case "start_from":
      return {
        label: `${t("issues.field.start")} (${t("issues.filter.from")})`,
        isUnknown: false,
        prefix: "standard",
      };
    case "start_to":
      return {
        label: `${t("issues.field.start")} (${t("issues.filter.to")})`,
        isUnknown: false,
        prefix: "standard",
      };
    case "start_date":
      return { label: t("issues.field.start"), isUnknown: false, prefix: "standard" };
    case "created_from":
      return {
        label: `${t("issues.field.created")} (${t("issues.filter.from")})`,
        isUnknown: false,
        prefix: "standard",
      };
    case "created_to":
      return {
        label: `${t("issues.field.created")} (${t("issues.filter.to")})`,
        isUnknown: false,
        prefix: "standard",
      };
    case "finished_from":
      return {
        label: `${t("issues.filter.finished")} (${t("issues.filter.from")})`,
        isUnknown: false,
        prefix: "standard",
      };
    case "finished_to":
      return {
        label: `${t("issues.filter.finished")} (${t("issues.filter.to")})`,
        isUnknown: false,
        prefix: "standard",
      };
    case "ready":
      return { label: t("issues.filter.start"), isUnknown: false, prefix: "standard" };
    case "blocked":
      return { label: t("issues.filter.start"), isUnknown: false, prefix: "standard" };
    case "standard":
      return { label: t("issues.filter.standard"), isUnknown: false, prefix: "standard" };
    case "agent_state":
      return { label: t("common.agent"), isUnknown: false, prefix: "standard" };
    default:
      return { label: key, isUnknown: true, prefix: "unknown" };
  }
}

function makeActionEntry(uid: string, action: AutomationAction): ActionEntry {
  const dueText: DueTextMap = {};
  if ((action.do === "set" || action.do === "create_issue") && action.due_in_days !== undefined) {
    dueText[action.do] = String(action.due_in_days);
  }
  return {
    uid,
    action,
    drafts: { [action.do]: action } as ActionKindDrafts,
    dueText,
  };
}

function activeDueText(entry: ActionEntry): string {
  if (entry.action.do !== "set" && entry.action.do !== "create_issue") return "";
  return entry.dueText[entry.action.do] ?? "";
}

function isActionEmpty(entry: ActionEntry): boolean {
  const { action } = entry;
  switch (action.do) {
    case "set":
      return (
        !action.status_id &&
        !action.type_id &&
        !action.priority &&
        !action.assignee_id &&
        !action.sprint_id &&
        !(action.add_label_ids && action.add_label_ids.length > 0) &&
        !(action.remove_label_ids && action.remove_label_ids.length > 0) &&
        action.due_in_days === undefined &&
        activeDueText(entry).trim() === ""
      );
    case "comment":
      return action.text.trim() === "";
    case "link":
      return action.issue_id.trim() === "";
    case "start_agent":
      return action.agent_id === "assignee" && !action.text?.trim();
    case "create_issue":
    case "notify":
      return false;
  }
}

function adaptActionsForNoIssue(entries: ActionEntry[]): {
  entries: ActionEntry[];
  openUids: string[];
  changed: boolean;
} {
  let changed = false;
  const openUids: string[] = [];
  const next = entries.map((entry) => {
    if (noIssueActionSet.has(entry.action.do)) return entry;
    if (isActionEmpty(entry)) {
      changed = true;
      const fallback = entry.drafts.create_issue ?? defaultAction("create_issue");
      return {
        ...entry,
        action: fallback,
        drafts: {
          ...entry.drafts,
          [entry.action.do]: entry.action,
          create_issue: fallback,
        } as ActionKindDrafts,
      };
    }
    openUids.push(entry.uid);
    return entry;
  });
  return { entries: changed ? next : entries, openUids, changed };
}

function withActionDraft(entry: ActionEntry, nextAction: AutomationAction): ActionEntry {
  return {
    ...entry,
    action: nextAction,
    drafts: {
      ...entry.drafts,
      [nextAction.do]: nextAction,
    } as ActionKindDrafts,
  };
}

function switchActionKind(entry: ActionEntry, nextKind: AutomationActionKind): ActionEntry {
  if (entry.action.do === nextKind) return entry;
  const savedDrafts = {
    ...entry.drafts,
    [entry.action.do]: entry.action,
  } as ActionKindDrafts;
  const restored = (savedDrafts[nextKind] ?? defaultAction(nextKind)) as AutomationAction;
  return {
    ...entry,
    action: restored,
    drafts: {
      ...savedDrafts,
      [nextKind]: restored,
    } as ActionKindDrafts,
  };
}

export type AutomationTab = "edit" | "trial" | "runs";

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

function cleanAction(action: AutomationAction, hasIssue: boolean): AutomationAction {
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
      if (action.due_in_days !== undefined && Number.isSafeInteger(action.due_in_days)) {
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
      if (hasIssue && action.child) next.child = true;
      if (action.status_id) next.status_id = action.status_id;
      if (action.type_id) next.type_id = action.type_id;
      if (action.priority) next.priority = action.priority;
      if (action.assignee_id) next.assignee_id = action.assignee_id;
      if (action.sprint_id) next.sprint_id = action.sprint_id;
      if (action.add_label_ids && action.add_label_ids.length > 0) {
        next.add_label_ids = action.add_label_ids;
      }
      if (action.due_in_days !== undefined && Number.isSafeInteger(action.due_in_days)) {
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

function cleanTriggerValue(trigger: AutomationTrigger): AutomationTrigger {
  const cleanTrigger: AutomationTrigger = { on: trigger.on };
  if (trigger.on === "schedule") {
    if (trigger.every?.trim()) cleanTrigger.every = trigger.every.trim();
    if (trigger.time?.trim()) cleanTrigger.time = trigger.time.trim();
    if (trigger.date?.trim()) cleanTrigger.date = trigger.date.trim();
  } else if (trigger.on === "pull.opened") {
    if (trigger.author?.trim()) cleanTrigger.author = trigger.author.trim();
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
  return cleanTrigger;
}

function canonicalizeValue(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(canonicalizeValue);
  if (value !== null && typeof value === "object") {
    const record = value as Record<string, unknown>;
    const out: Record<string, unknown> = {};
    for (const key of Object.keys(record).sort()) {
      if (record[key] !== undefined) {
        out[key] = canonicalizeValue(record[key]);
      }
    }
    return out;
  }
  return value;
}

function canonicalJSON(value: unknown): string {
  return JSON.stringify(canonicalizeValue(value));
}

function payloadFromState(state: {
  name: string;
  enabled: boolean;
  trigger: AutomationTrigger;
  knownCond: Partial<Record<EditableConditionKey, string>>;
  otherCond: [string, string][];
  actions: ActionEntry[];
  afterRules: boolean;
  maxPerHour: string;
  includeRevision: boolean;
  revision?: number;
}): AutomationInput {
  const condition =
    state.trigger.on === "release.released" || state.trigger.on === "pull.opened"
      ? {}
      : buildCondition(state.knownCond, state.otherCond);
  const cleanTrigger = cleanTriggerValue(state.trigger);
  const hasIssue = triggerHasIssue(cleanTrigger.on, Object.keys(condition).length);
  const parsedMax = parseStrictInteger(state.maxPerHour);

  return {
    name: state.name.trim(),
    enabled: state.enabled,
    trigger: cleanTrigger,
    condition,
    actions: state.actions.map((entry) => cleanAction(entry.action, hasIssue)),
    after_rules: state.afterRules,
    ...(parsedMax !== null ? { max_per_hour: parsedMax } : {}),
    ...(state.includeRevision && state.revision !== undefined ? { revision: state.revision } : {}),
  };
}

function buildCondition(
  knownCond: Partial<Record<EditableConditionKey, string>>,
  otherCond: [string, string][],
): Record<string, string> {
  const condition: Record<string, string> = {};
  for (const [key, value] of otherCond) {
    if (value !== "") condition[key] = value;
  }
  for (const key of editableConditionKeys) {
    const value = knownCond[key];
    if (value) condition[key] = value;
  }
  return condition;
}

function snapshotState(state: {
  name: string;
  enabled: boolean;
  trigger: AutomationTrigger;
  knownCond: Partial<Record<EditableConditionKey, string>>;
  otherCond: [string, string][];
  actions: ActionEntry[];
  afterRules: boolean;
  maxPerHour: string;
  fromNumberDraft?: string;
  toNumberDraft?: string;
}): string {
  const known: Record<string, string> = {};
  for (const key of editableConditionKeys) {
    if (state.knownCond[key]) known[key] = state.knownCond[key] as string;
  }
  return JSON.stringify({
    name: state.name,
    enabled: state.enabled,
    trigger: state.trigger,
    known,
    other: state.otherCond,
    actions: state.actions.map((entry) => ({
      action: entry.action,
      dueText: activeDueText(entry),
    })),
    afterRules: state.afterRules,
    maxPerHour: state.maxPerHour,
    ...(state.fromNumberDraft ? { fromNumberDraft: state.fromNumberDraft } : {}),
    ...(state.toNumberDraft ? { toNumberDraft: state.toNumberDraft } : {}),
  });
}

function trialSnapshotState(state: {
  enabled: boolean;
  trigger: AutomationTrigger;
  knownCond: Partial<Record<EditableConditionKey, string>>;
  otherCond: [string, string][];
  actions: ActionEntry[];
  afterRules: boolean;
  maxPerHour: string;
  fromNumberDraft?: string;
  toNumberDraft?: string;
}): string {
  const cleanTrigger = cleanTriggerValue(state.trigger);
  const condition =
    cleanTrigger.on === "release.released" || cleanTrigger.on === "pull.opened"
      ? {}
      : buildCondition(state.knownCond, state.otherCond);
  const hasIssue = triggerHasIssue(cleanTrigger.on, Object.keys(condition).length);
  const parsedMax = parseStrictInteger(state.maxPerHour);
  return canonicalJSON({
    enabled: Boolean(state.enabled),
    trigger: cleanTrigger,
    condition,
    actions: state.actions.map((entry) => cleanAction(entry.action, hasIssue)),
    rawInvalidDues: state.actions.map((entry) => {
      const raw = activeDueText(entry).trim();
      return raw !== "" && parseStrictInteger(raw) === null ? raw : "";
    }),
    after_rules: Boolean(state.afterRules),
    max_per_hour: parsedMax !== null ? parsedMax : state.maxPerHour.trim(),
    ...(state.fromNumberDraft ? { fromNumberDraft: state.fromNumberDraft } : {}),
    ...(state.toNumberDraft ? { toNumberDraft: state.toNumberDraft } : {}),
  });
}

interface ValidationResult {
  errors: Record<string, string>;
  firstKey: string | null;
  openAdvanced: boolean;
  openActionUids: string[];
}

function errorElementId(key: string): string {
  if (key === "name") return "automation-name";
  if (key === "maxPerHour") return "automation-max-per-hour";
  if (key === "trigger.time") return "auto-schedule-time";
  if (key === "trigger.author") return "auto-trigger-author";
  if (key === "trigger.from") return "auto-trigger-from";
  if (key === "trigger.to") return "auto-trigger-to";
  if (key.startsWith("action.")) {
    const rest = key.slice("action.".length);
    const dot = rest.indexOf(".");
    if (dot === -1) return `automation-action-${rest}`;
    return `automation-action-${rest.slice(0, dot)}-${rest.slice(dot + 1)}`;
  }
  return "automation-section-when";
}

function validateDraft(state: {
  requireName: boolean;
  name: string;
  trigger: AutomationTrigger;
  hasIssue: boolean;
  actions: ActionEntry[];
  maxPerHour: string;
  agents: PickerUser[];
  isNumberTrigger?: boolean;
  fromNumberDraft?: string;
  toNumberDraft?: string;
}): ValidationResult {
  const errors: Record<string, string> = {};
  const openActionUids: string[] = [];
  let openAdvanced = false;
  let firstKey: string | null = null;
  const setError = (key: string, message: string, actionUid?: string) => {
    if (key in errors) return;
    errors[key] = message;
    firstKey ??= key;
    if (actionUid && !openActionUids.includes(actionUid)) openActionUids.push(actionUid);
  };

  if (state.requireName) {
    const trimmedName = state.name.trim();
    if (!trimmedName) {
      setError("name", t("settings.automations.error.nameRequired"));
    } else if ([...trimmedName].length > maxNameLength) {
      setError("name", t("settings.automations.error.nameTooLong"));
    }
  }

  if (state.trigger.on === "schedule" && state.trigger.time?.trim()) {
    if (!timePattern.test(state.trigger.time.trim())) {
      setError("trigger.time", t("settings.automations.error.timeFormat"));
    }
  }

  if (state.trigger.on === "issue.changed" && state.trigger.field) {
    let fromCount = state.trigger.from?.length ?? 0;
    let toCount = state.trigger.to?.length ?? 0;
    if (state.isNumberTrigger) {
      const fromDraft = state.fromNumberDraft?.trim() ?? "";
      if (fromDraft) {
        const parsed = parsePlainDecimal(fromDraft);
        if (!parsed.ok) {
          setError("trigger.from", decimalErrorText(parsed.reason));
        } else if (!state.trigger.from?.includes(parsed.value)) {
          fromCount += 1;
        }
      }
      const toDraft = state.toNumberDraft?.trim() ?? "";
      if (toDraft) {
        const parsed = parsePlainDecimal(toDraft);
        if (!parsed.ok) {
          setError("trigger.to", decimalErrorText(parsed.reason));
        } else if (!state.trigger.to?.includes(parsed.value)) {
          toCount += 1;
        }
      }
    }
    if (fromCount > maxRuleValues) {
      setError("trigger.from", t("settings.automations.error.valuesLimit"));
    }
    if (toCount > maxRuleValues) {
      setError("trigger.to", t("settings.automations.error.valuesLimit"));
    }
  }

  const isRelease = state.trigger.on === "release.released";
  const isPullOpened = state.trigger.on === "pull.opened";
  if (isPullOpened && state.trigger.author?.trim() && !isValidPullAuthor(state.trigger.author)) {
    setError("trigger.author", t("settings.automations.error.pullAuthor"));
  }
  const agentIds = new Set(state.agents.map((a) => a.id));
  const startingUids: string[] = [];
  const placeholderVars = { key: "{{key}}", title: "{{title}}" };

  for (const entry of state.actions) {
    const { uid, action } = entry;
    if (!state.hasIssue && !noIssueActionSet.has(action.do)) {
      setError(
        `action.${uid}`,
        t(
          isRelease
            ? "settings.automations.error.actionNeedsIssueRelease"
            : isPullOpened
              ? "settings.automations.error.actionNeedsIssuePull"
              : "settings.automations.error.actionNeedsIssueSchedule",
        ),
        uid,
      );
      continue;
    }

    switch (action.do) {
      case "set": {
        const dueRaw = activeDueText(entry).trim();
        if (dueRaw !== "") {
          const parsedDue = parseStrictInteger(dueRaw);
          if (parsedDue === null || parsedDue < 0 || parsedDue > maxDueInDays) {
            setError(`action.${uid}.due_in_days`, t("settings.automations.error.dueInDays"), uid);
          }
        }
        const hasAny =
          Boolean(action.status_id) ||
          Boolean(action.type_id) ||
          Boolean(action.priority) ||
          Boolean(action.assignee_id) ||
          Boolean(action.sprint_id) ||
          Boolean(action.add_label_ids && action.add_label_ids.length > 0) ||
          Boolean(action.remove_label_ids && action.remove_label_ids.length > 0) ||
          dueRaw !== "";
        if (!hasAny) {
          setError(`action.${uid}`, t("settings.automations.error.setEmpty"), uid);
        }
        break;
      }
      case "comment": {
        if (!action.text.trim()) {
          setError(`action.${uid}.text`, t("settings.automations.error.commentRequired"), uid);
        } else if (textBytes(action.text) > maxRuleTextBytes) {
          setError(`action.${uid}.text`, t("settings.automations.error.textTooLong"), uid);
        } else if (action.text.includes("{{title}}")) {
          setError(
            `action.${uid}.text`,
            t("settings.automations.error.titlePlaceholderOnly", placeholderVars),
            uid,
          );
        }
        break;
      }
      case "create_issue": {
        if (!action.title.trim()) {
          setError(`action.${uid}.title`, t("settings.automations.error.titleRequired"), uid);
        } else if (textBytes(action.title) > maxRuleTextBytes) {
          setError(`action.${uid}.title`, t("settings.automations.error.textTooLong"), uid);
        } else if (
          !state.hasIssue &&
          (action.title.includes("{{key}}") || action.title.includes("{{title}}"))
        ) {
          setError(
            `action.${uid}.title`,
            t("settings.automations.error.noIssuePlaceholder", placeholderVars),
            uid,
          );
        }
        const desc = action.description ?? "";
        if (textBytes(desc) > maxRuleTextBytes) {
          setError(`action.${uid}.description`, t("settings.automations.error.textTooLong"), uid);
        } else if (!state.hasIssue && (desc.includes("{{key}}") || desc.includes("{{title}}"))) {
          setError(
            `action.${uid}.description`,
            t("settings.automations.error.noIssuePlaceholder", placeholderVars),
            uid,
          );
        } else if (desc.includes("{{title}}")) {
          setError(
            `action.${uid}.description`,
            t("settings.automations.error.titlePlaceholderOnly", placeholderVars),
            uid,
          );
        }
        const dueRaw = activeDueText(entry).trim();
        if (dueRaw !== "") {
          const parsedDue = parseStrictInteger(dueRaw);
          if (parsedDue === null || parsedDue < 0 || parsedDue > maxDueInDays) {
            setError(`action.${uid}.due_in_days`, t("settings.automations.error.dueInDays"), uid);
          }
        }
        if (action.assignee_id && agentIds.has(action.assignee_id)) {
          startingUids.push(uid);
        }
        break;
      }
      case "link": {
        if (!action.issue_id.trim()) {
          setError(
            `action.${uid}.issue_id`,
            t("settings.automations.error.linkIssueRequired"),
            uid,
          );
        }
        break;
      }
      case "notify": {
        if (action.to.length === 0) {
          setError(
            `action.${uid}.to`,
            t("settings.automations.error.notifyRecipientsRequired"),
            uid,
          );
        } else if (action.to.length > maxRuleValues) {
          setError(`action.${uid}.to`, t("settings.automations.error.notifyRecipientsLimit"), uid);
        } else if (
          !state.hasIssue &&
          action.to.some((recipient) => recipient === "assignee" || recipient === "reporter")
        ) {
          setError(
            `action.${uid}.to`,
            t(
              isRelease
                ? "settings.automations.error.notifyIssueRecipientRelease"
                : isPullOpened
                  ? "settings.automations.error.notifyIssueRecipientPull"
                  : "settings.automations.error.notifyIssueRecipientSchedule",
            ),
            uid,
          );
        }
        if (!action.text.trim()) {
          setError(`action.${uid}.text`, t("settings.automations.error.messageRequired"), uid);
        } else if (textBytes(action.text) > maxRuleTextBytes) {
          setError(`action.${uid}.text`, t("settings.automations.error.textTooLong"), uid);
        } else if (
          !state.hasIssue &&
          (action.text.includes("{{key}}") || action.text.includes("{{title}}"))
        ) {
          setError(
            `action.${uid}.text`,
            t("settings.automations.error.noIssuePlaceholder", placeholderVars),
            uid,
          );
        } else if (action.text.includes("{{title}}")) {
          setError(
            `action.${uid}.text`,
            t("settings.automations.error.titlePlaceholderOnly", placeholderVars),
            uid,
          );
        }
        break;
      }
      case "start_agent": {
        if (!action.agent_id) {
          setError(`action.${uid}.agent_id`, t("settings.automations.error.agentRequired"), uid);
        }
        const text = action.text ?? "";
        if (textBytes(text) > maxRuleTextBytes) {
          setError(`action.${uid}.text`, t("settings.automations.error.textTooLong"), uid);
        } else if (text.includes("{{title}}")) {
          setError(
            `action.${uid}.text`,
            t("settings.automations.error.titlePlaceholderOnly", placeholderVars),
            uid,
          );
        }
        startingUids.push(uid);
        break;
      }
    }
  }

  if (startingUids.length > 1) {
    for (const uid of startingUids) {
      setError(`action.${uid}`, t("settings.automations.error.oneAgentOnly"), uid);
    }
  }

  const parsedMax = parseStrictInteger(state.maxPerHour);
  if (parsedMax === null || parsedMax < 1 || parsedMax > maxRunsPerHour) {
    setError("maxPerHour", t("settings.automations.error.maxPerHour"));
    openAdvanced = true;
  }

  return { errors, firstKey, openAdvanced, openActionUids };
}

function draftFromRule(
  rule: Automation | null,
  makeUid: () => string,
  example?: ResolvedAutomationExample["draft"],
) {
  const source = rule ?? example ?? null;
  const cond = splitConditions(source?.condition ?? {});
  const actions: ActionEntry[] = (
    source?.actions.length ? source.actions : [{ do: "comment", text: "" } as AutomationAction]
  ).map((action) => makeActionEntry(makeUid(), action));
  return {
    name: source?.name ?? "",
    enabled: source?.enabled ?? false,
    trigger: source?.trigger ?? ({ on: "issue.created" } as AutomationTrigger),
    knownCond: cond.known,
    otherCond: cond.other,
    actions,
    afterRules: source?.after_rules ?? false,
    maxPerHour: String(source?.max_per_hour ?? defaultMaxPerHour),
  };
}

function countConditions(
  knownCond: Partial<Record<EditableConditionKey, string>>,
  otherCond: [string, string][],
): number {
  let count = otherCond.length;
  for (const key of editableConditionKeys) {
    if (knownCond[key]) count += 1;
  }
  return count;
}

export function AutomationRulePage({
  rule: incomingRule,
  remoteError = null,
  readOnly = false,
  initialTab = "edit",
  initialExample,
}: {
  rule: Automation | null;
  remoteError?: unknown;
  readOnly?: boolean;
  initialTab?: AutomationTab;
  initialExample?: ResolvedAutomationExample;
}) {
  const project = useProject();
  const workspace = useWorkspace();
  const account = useAccount();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const create = useCreateAutomation(project.id);
  const update = useUpdateAutomation(project.id);
  const remove = useDeleteAutomation(project.id);
  const trial = useTryAutomation(project.id);

  const labelsQuery = useLabels(workspace.id);
  const membersQuery = useMembers(workspace.id);
  const labels = labelsQuery.data ?? [];
  const sprints = useSprints(project.id).data ?? [];
  const releases = useReleases(project.id).data ?? [];
  const members = membersQuery.data ?? [];
  const workspaceAgents = useWorkspaceAgents(workspace.id).data;
  const findUser = useFindUser(workspace.id);

  const users = useMemo(() => members.map((m) => m.user), [members]);
  const activeUsers = useMemo(() => users.filter((u) => u.disabled_at === null), [users]);
  const agents = useMemo(() => users.filter((u) => u.kind === "agent"), [users]);
  const activeAgents = useMemo(() => activeUsers.filter((u) => u.kind === "agent"), [activeUsers]);
  const noRunnerAgentIds = useMemo(() => {
    const ids = new Set<string>();
    for (const agent of agents) {
      if (isProgramAgent(agent)) ids.add(agent.id);
    }
    for (const wsAgent of workspaceAgents ?? []) {
      if (wsAgent.now.kind === "no_runner") ids.add(wsAgent.id);
    }
    return ids;
  }, [agents, workspaceAgents]);

  const [knownIssues, setKnownIssues] = useState<Record<string, IssueChoice>>({});
  const rememberIssue = useCallback((choice: IssueChoice) => {
    setKnownIssues((prev) => ({
      ...prev,
      [choice.id]: choice,
      [choice.key]: choice,
    }));
  }, []);

  const lookup = useMemo<AutomationLookup>(
    () => ({
      statuses: project.statuses,
      types: project.types,
      labels,
      sprints,
      releases,
      fields: project.fields,
      users,
    }),
    [project.statuses, project.types, project.fields, labels, sprints, releases, users],
  );

  const nextUidRef = useRef(0);
  const makeUid = useCallback(() => {
    nextUidRef.current += 1;
    return `act-${nextUidRef.current}`;
  }, []);

  const [localRule, setLocalRule] = useState<Automation | null>(incomingRule);
  const [baseRevision, setBaseRevision] = useState<number | undefined>(incomingRule?.revision);
  const [draftEpoch, setDraftEpoch] = useState(0);
  // Capture the example snapshot once alongside initialDraftRef so later refetches do not hide warnings still matching the form.
  const [initialExampleState] = useState<ResolvedAutomationExample | null>(
    () => initialExample ?? null,
  );
  const initialDraftRef = useRef<ReturnType<typeof draftFromRule> | null>(null);
  if (initialDraftRef.current === null) {
    initialDraftRef.current = draftFromRule(incomingRule, makeUid, initialExampleState?.draft);
  }
  const initialDraft = initialDraftRef.current;

  const [name, setName] = useState(initialDraft.name);
  const [enabled, setEnabled] = useState(initialDraft.enabled);
  const [trigger, setTrigger] = useState<AutomationTrigger>(initialDraft.trigger);
  const [knownCond, setKnownCond] = useState<Partial<Record<EditableConditionKey, string>>>(
    initialDraft.knownCond,
  );
  const [otherCond, setOtherCond] = useState<[string, string][]>(initialDraft.otherCond);
  const [actions, setActions] = useState<ActionEntry[]>(initialDraft.actions);
  const [afterRules, setAfterRules] = useState(initialDraft.afterRules);
  const [maxPerHour, setMaxPerHour] = useState(initialDraft.maxPerHour);
  const [fromNumberDraft, setFromNumberDraft] = useState("");
  const [toNumberDraft, setToNumberDraft] = useState("");
  const [baseline, setBaseline] = useState(() => snapshotState(initialDraft));

  // Side-column facts always read from the newest known server version, even while editing.
  const rule =
    incomingRule &&
    (!localRule || incomingRule.id !== localRule.id || incomingRule.revision >= localRule.revision)
      ? incomingRule
      : localRule;

  const exampleMissingBanner = useMemo(() => {
    if (rule || !initialExampleState) return null;
    return activeExampleMissingBanner({
      initial: initialExampleState,
      trigger,
      knownCond,
      actions: actions.map((entry) => entry.action),
      project,
      labels: labelsQuery.data,
      members: membersQuery.data,
      meId: account.id,
    });
  }, [
    rule,
    initialExampleState,
    trigger,
    knownCond,
    actions,
    project,
    labelsQuery.data,
    membersQuery.data,
    account.id,
  ]);

  const [tab, setTabState] = useState<AutomationTab>(() =>
    initialTab === "runs" && incomingRule ? "runs" : "edit",
  );
  const [ifOpen, setIfOpen] = useState(
    () => countConditions(initialDraft.knownCond, initialDraft.otherCond) > 0,
  );
  const [openActionIds, setOpenActionIds] = useState<Set<string>>(() => {
    if (initialDraft.actions.length === 1 && initialDraft.actions[0]) {
      return new Set([initialDraft.actions[0].uid]);
    }
    return new Set();
  });
  const [advancedOpen, setAdvancedOpen] = useState(
    () => initialDraft.afterRules || initialDraft.maxPerHour !== String(defaultMaxPerHour),
  );

  const [trialResult, setTrialResult] = useState<AutomationTrial | null>(null);
  const [trialSnapshot, setTrialSnapshot] = useState<string | null>(null);
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({});
  const [removedActions, setRemovedActions] = useState<RemovedAction[]>([]);
  const [removedConditions, setRemovedConditions] = useState<RemovedCondition[]>([]);
  const [conflict, setConflict] = useState<ConflictState | null>(null);
  const [confirmDiscard, setConfirmDiscard] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);

  const scrollRef = useRef<HTMLDivElement>(null);
  const trialRef = useRef<HTMLDivElement>(null);
  const formRef = useRef<HTMLFormElement>(null);
  const actionUndoRef = useRef<HTMLButtonElement>(null);
  const conditionUndoRef = useRef<HTMLButtonElement>(null);
  const onNewRouteRef = useRef(incomingRule === null);
  const savingRef = useRef(false);
  const editVersionRef = useRef(0);
  const allowLeaveRef = useRef(false);

  const isNumberTrigger = useMemo(() => {
    if (trigger.on !== "issue.changed" || !trigger.field) return false;
    if (trigger.field === "estimate") return true;
    if (!trigger.field.startsWith("field:")) return false;
    return project.fields.find((f) => `field:${f.id}` === trigger.field)?.type === "number";
  }, [trigger.on, trigger.field, project.fields]);
  const resolvedTrigger = useMemo<AutomationTrigger>(
    () =>
      isNumberTrigger
        ? {
            ...trigger,
            from: mergePendingNumber(trigger.from, fromNumberDraft),
            to: mergePendingNumber(trigger.to, toNumberDraft),
          }
        : trigger,
    [isNumberTrigger, trigger, fromNumberDraft, toNumberDraft],
  );
  const activeFromNumberDraft = isNumberTrigger ? fromNumberDraft : "";
  const activeToNumberDraft = isNumberTrigger ? toNumberDraft : "";

  const currentSnapshot = useMemo(
    () =>
      snapshotState({
        name,
        enabled,
        trigger,
        knownCond,
        otherCond,
        actions,
        afterRules,
        maxPerHour,
        fromNumberDraft: activeFromNumberDraft,
        toNumberDraft: activeToNumberDraft,
      }),
    [
      name,
      enabled,
      trigger,
      knownCond,
      otherCond,
      actions,
      afterRules,
      maxPerHour,
      activeFromNumberDraft,
      activeToNumberDraft,
    ],
  );
  const currentSnapshotRef = useRef(currentSnapshot);
  currentSnapshotRef.current = currentSnapshot;
  // Keep dirty true even if readOnly flips on while the user has unsaved edits.
  const dirty = currentSnapshot !== baseline;
  const dirtyRef = useRef(dirty);
  dirtyRef.current = dirty;
  const baselineRef = useRef(baseline);
  baselineRef.current = baseline;
  const localRuleRef = useRef(localRule);
  localRuleRef.current = localRule;
  const baseRevisionRef = useRef(baseRevision);
  baseRevisionRef.current = baseRevision;
  const conflictRef = useRef(conflict);
  conflictRef.current = conflict;

  useUnsaved(dirty);

  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) =>
      !allowLeaveRef.current && dirtyRef.current && current.pathname !== next.pathname,
    withResolver: true,
    enableBeforeUnload: false,
  });

  // Normalize "trial" tab back to "edit" when the content area grows wide enough for the rail.
  useEffect(() => {
    const element = scrollRef.current;
    if (!element) return;
    const observer = new ResizeObserver(() => {
      if (element.clientWidth >= wideWidth) {
        setTabState((prev) => (prev === "trial" ? "edit" : prev));
      }
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  const clearErrorKeys = useCallback((...keysToClear: string[]) => {
    setFieldErrors((prev) => {
      let next: Record<string, string> | null = null;
      for (const key of keysToClear) {
        if (key in prev) {
          next ??= { ...prev };
          delete next[key];
        }
      }
      return next ?? prev;
    });
  }, []);

  const clearActionErrors = useCallback((uid: string) => {
    const exact = `action.${uid}`;
    const prefix = `${exact}.`;
    setFieldErrors((prev) => {
      let next: Record<string, string> | null = null;
      for (const key of Object.keys(prev)) {
        if (key === exact || key.startsWith(prefix)) {
          next ??= { ...prev };
          delete next[key];
        }
      }
      return next ?? prev;
    });
  }, []);

  const clearTransientErrors = useCallback(() => {
    if (trial.error) trial.reset();
    if (!conflictRef.current) {
      if (localRuleRef.current && update.error) update.reset();
      if (!localRuleRef.current && create.error) create.reset();
    }
  }, [trial, update, create]);

  const focusErrorField = useCallback((key: string) => {
    requestAnimationFrame(() => {
      const target =
        document.getElementById(errorElementId(key)) ??
        document.getElementById("automation-section-when");
      if (!target) return;
      target.scrollIntoView?.({ block: "nearest" });
      if (target instanceof HTMLElement) target.focus({ preventScroll: true });
    });
  }, []);

  const applyDraft = useCallback(
    (
      nextDraft: ReturnType<typeof draftFromRule>,
      nextSnapshot: string,
      options: { keepFolds: boolean },
    ) => {
      setName(nextDraft.name);
      setEnabled(nextDraft.enabled);
      setTrigger(nextDraft.trigger);
      setKnownCond(nextDraft.knownCond);
      setOtherCond(nextDraft.otherCond);
      if (options.keepFolds) {
        setActions((prev) =>
          prev.length === nextDraft.actions.length
            ? nextDraft.actions.map((entry, idx) =>
                makeActionEntry(prev[idx]?.uid ?? entry.uid, entry.action),
              )
            : nextDraft.actions,
        );
        if (countConditions(nextDraft.knownCond, nextDraft.otherCond) > 0) setIfOpen(true);
        if (nextDraft.afterRules || nextDraft.maxPerHour !== String(defaultMaxPerHour)) {
          setAdvancedOpen(true);
        }
        if (nextDraft.actions.length === 1 && nextDraft.actions[0]) {
          const singleUid = nextDraft.actions[0].uid;
          setOpenActionIds((prev) => (prev.size === 0 ? new Set([singleUid]) : prev));
        }
      } else {
        setActions(nextDraft.actions);
        setIfOpen(countConditions(nextDraft.knownCond, nextDraft.otherCond) > 0);
        setOpenActionIds(
          nextDraft.actions.length === 1 && nextDraft.actions[0]
            ? new Set([nextDraft.actions[0].uid])
            : new Set(),
        );
        setAdvancedOpen(nextDraft.afterRules || nextDraft.maxPerHour !== String(defaultMaxPerHour));
      }
      setAfterRules(nextDraft.afterRules);
      setMaxPerHour(nextDraft.maxPerHour);
      setFromNumberDraft("");
      setToNumberDraft("");
      setBaseline(nextSnapshot);
      setFieldErrors({});
      setRemovedActions([]);
      setRemovedConditions([]);
      setDraftEpoch((n) => n + 1);
    },
    [],
  );

  // Adopt newer server data automatically when the form has no unsaved changes.
  useEffect(() => {
    if (!incomingRule || savingRef.current || dirtyRef.current || conflictRef.current) return;
    const currentLocal = localRuleRef.current;
    const currentBaseRev = baseRevisionRef.current ?? 0;
    if (currentLocal && incomingRule.revision < currentBaseRev) return;
    if (currentLocal && incomingRule === currentLocal) return;
    const nextDraft = draftFromRule(incomingRule, makeUid);
    const nextSnapshot = snapshotState(nextDraft);
    const draftChanged = nextSnapshot !== baselineRef.current;
    setLocalRule(incomingRule);
    if (incomingRule.revision !== baseRevisionRef.current) {
      setBaseRevision(incomingRule.revision);
    }
    if (draftChanged) {
      applyDraft(nextDraft, nextSnapshot, { keepFolds: true });
    }
  }, [incomingRule, makeUid, applyDraft]);

  const isWide = () => (scrollRef.current?.clientWidth ?? 0) >= wideWidth;

  const setTab = (next: AutomationTab) => {
    const target: AutomationTab = next === "runs" && !rule ? "edit" : next;
    setTabState(target);
    if (rule && !onNewRouteRef.current) {
      void navigate({
        to: "/settings/w/$slug/p/$projectKey/automations/$automationId",
        params: { slug: workspace.slug, projectKey: project.key, automationId: rule.id },
        search: target === "runs" ? { tab: "runs" } : {},
        replace: true,
      });
    }
    if (scrollRef.current) scrollRef.current.scrollTop = 0;
  };

  const listPath = {
    to: "/settings/w/$slug/p/$projectKey/automations" as const,
    params: { slug: workspace.slug, projectKey: project.key },
  };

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
  const priorityOptions = useMemo<PickerOption[]>(
    () => priorities.map((p) => ({ value: p, label: t(`common.priority.${p}`) })),
    [],
  );
  const categoryOptions = useMemo<PickerOption[]>(
    () => categories.map((c) => ({ value: c, label: t(`common.category.${c}`) })),
    [],
  );

  const userOptionsFor = (selected: readonly string[], emptyLabel: string): PickerOption[] => {
    const selectedSet = new Set(selected);
    const seen = new Set<string>();
    const options: PickerOption[] = [];
    for (const user of users) {
      if (user.disabled_at !== null && !selectedSet.has(user.id)) continue;
      seen.add(user.id);
      const name = personName(user);
      options.push({
        value: user.id,
        label:
          user.disabled_at !== null ? t("settings.automations.agent.disabled", { name }) : name,
      });
    }
    for (const id of selected) {
      if (id === "me" || id === "none" || seen.has(id)) continue;
      const found = findUser(id);
      options.push({ value: id, label: found ? personName(found) : t("common.unknownUser") });
    }
    return [{ value: "none", label: emptyLabel }, ...options];
  };

  const withStoredValues = (
    options: readonly PickerOption[],
    selected: readonly string[],
  ): PickerOption[] => {
    const known = new Set(options.map((opt) => opt.value));
    const extras = selected
      .filter((value) => !known.has(value))
      .map((value) => ({ value, label: value }));
    return extras.length > 0 ? [...options, ...extras] : [...options];
  };

  const conditionOptionsFor = (key: EditableConditionKey): PickerOption[] => {
    const { values } = splitNegation(parseList(knownCond[key] ?? ""));
    switch (key) {
      case "status_id":
        return withStoredValues(statusOptions, values);
      case "category":
        return withStoredValues(categoryOptions, values);
      case "type_id":
        return withStoredValues(typeOptions, values);
      case "priority":
        return withStoredValues(priorityOptions, values);
      case "label_id":
        return withStoredValues(labelOptions, values);
      case "assignee_id":
        return [
          { value: "me", label: t("settings.automations.condition.me") },
          ...userOptionsFor(values, t("common.userPicker.unassigned")),
        ];
    }
  };

  const triggerValueOptions = (
    field: string | undefined,
    selected: readonly string[],
  ): PickerOption[] | null => {
    const emptyOpt = { value: "none", label: t("settings.automations.value.empty") };
    switch (field) {
      case "status_id":
        return withStoredValues([emptyOpt, ...statusOptions], selected);
      case "type_id":
        return withStoredValues([emptyOpt, ...typeOptions], selected);
      case "priority":
        return withStoredValues(priorityOptions, selected);
      case "sprint_id":
        return withStoredValues([emptyOpt, ...sprintOptions], selected);
      case "label_ids":
        return withStoredValues(labelOptions, selected);
      case "release_ids":
        return withStoredValues(releaseOptions, selected);
      default:
        if (field?.startsWith("field:")) {
          const customField = project.fields.find((f) => `field:${f.id}` === field);
          if (customField?.type === "select" || customField?.type === "multi_select") {
            const visibleOptions = customField.options
              .filter((opt) => !customField.hidden_options.includes(opt) || selected.includes(opt))
              .map((opt) => ({ value: opt, label: opt }));
            return withStoredValues([emptyOpt, ...visibleOptions], selected);
          }
          if (customField?.type === "checkbox") {
            return withStoredValues(
              [
                emptyOpt,
                { value: "true", label: t("issues.filter.checked") },
                { value: "false", label: t("issues.filter.unchecked") },
              ],
              selected,
            );
          }
        }
        return null;
    }
  };

  const buildPayload = (revisionOverride?: number): AutomationInput =>
    payloadFromState({
      name,
      enabled,
      trigger: resolvedTrigger,
      knownCond,
      otherCond,
      actions,
      afterRules,
      maxPerHour,
      includeRevision: rule !== null,
      revision: revisionOverride ?? baseRevision,
    });

  const commitValidNumberDrafts = (): {
    savedSnapshot: string;
    trialSnapshot: string;
  } | null => {
    if (!isNumberTrigger) return null;
    const fromParsed = fromNumberDraft.trim() ? parsePlainDecimal(fromNumberDraft) : null;
    const toParsed = toNumberDraft.trim() ? parsePlainDecimal(toNumberDraft) : null;
    const nextFromDraft = fromParsed?.ok ? "" : fromNumberDraft;
    const nextToDraft = toParsed?.ok ? "" : toNumberDraft;
    if (nextFromDraft === fromNumberDraft && nextToDraft === toNumberDraft) return null;
    setTrigger(resolvedTrigger);
    setFromNumberDraft(nextFromDraft);
    setToNumberDraft(nextToDraft);
    return {
      savedSnapshot: snapshotState({
        name,
        enabled,
        trigger: resolvedTrigger,
        knownCond,
        otherCond,
        actions,
        afterRules,
        maxPerHour,
        fromNumberDraft: nextFromDraft,
        toNumberDraft: nextToDraft,
      }),
      trialSnapshot: trialSnapshotState({
        enabled,
        trigger: resolvedTrigger,
        knownCond,
        otherCond,
        actions,
        afterRules,
        maxPerHour,
        fromNumberDraft: nextFromDraft,
        toNumberDraft: nextToDraft,
      }),
    };
  };

  const applySavedRule = (saved: Automation, options: { keepFolds: boolean }) => {
    const nextDraft = draftFromRule(saved, makeUid);
    const nextSnapshot = snapshotState(nextDraft);
    setLocalRule(saved);
    setBaseRevision(saved.revision);
    applyDraft(nextDraft, nextSnapshot, options);
    setConflict(null);
    return nextDraft;
  };

  const revealError = (error: unknown, switchToEdit: boolean) => {
    if (!(error instanceof ApiError) || !error.detail) return;
    const detail = error.detail;
    let targetId: string | undefined;

    const actionMatch = /^Action (\d+):/i.exec(detail);
    if (actionMatch) {
      const idx = Number(actionMatch[1]) - 1;
      const entry = actions[idx];
      if (entry) {
        setOpenActionIds((prev) => {
          const next = new Set(prev);
          next.add(entry.uid);
          return next;
        });
        targetId = `automation-action-${entry.uid}`;
      }
    }
    if (/starts at most one agent/i.test(detail)) {
      const agentIds = new Set(agents.map((a) => a.id));
      const matching = actions.filter(
        (entry) =>
          entry.action.do === "start_agent" ||
          (entry.action.do === "create_issue" &&
            entry.action.assignee_id !== undefined &&
            agentIds.has(entry.action.assignee_id)),
      );
      if (matching.length > 0) {
        setOpenActionIds((prev) => {
          const next = new Set(prev);
          for (const entry of matching) next.add(entry.uid);
          return next;
        });
        targetId ??= `automation-action-${matching[0]?.uid}`;
      }
    }
    const hasCustomFieldCondition = otherCond.some(([k]) =>
      /^(field|field_from|field_to|field_empty)\./.test(k),
    );
    if (
      /condition|release has no issue/i.test(detail) ||
      (hasCustomFieldCondition && /is no (custom )?field of this project/i.test(detail)) ||
      (trigger.on === "schedule" && /no issue to act on/i.test(detail))
    ) {
      setIfOpen(true);
      targetId ??= "automation-section-if";
    }
    if (/max_per_hour|after_rules/i.test(detail)) {
      setAdvancedOpen(true);
      targetId ??= "automation-section-advanced";
    }
    if (targetId && switchToEdit) {
      setTabState("edit");
      const id = targetId;
      requestAnimationFrame(() => {
        document.getElementById(id)?.scrollIntoView({ block: "nearest" });
      });
    }
  };

  const fetchLatest = async (): Promise<Automation | null> => {
    if (!rule) return null;
    setConflict((prev) => ({
      latest: prev?.latest ?? null,
      loading: true,
      error: null,
      deleted: false,
      comparing: prev?.comparing ?? false,
    }));
    try {
      // Fetch directly so a 404 during a conflict never clears the parent route cache and wipes the draft.
      const fresh = await api.get<Automation>(`/projects/${project.id}/automations/${rule.id}`);
      setConflict((prev) =>
        prev ? { ...prev, latest: fresh, loading: false, error: null, deleted: false } : null,
      );
      return fresh;
    } catch (err) {
      const deleted = err instanceof ApiError && err.code === "not_found";
      setConflict((prev) =>
        prev ? { ...prev, loading: false, error: deleted ? null : err, deleted } : null,
      );
      return null;
    }
  };

  const runValidation = (requireName: boolean): boolean => {
    const result = validateDraft({
      requireName,
      name,
      trigger,
      hasIssue,
      actions,
      maxPerHour,
      agents,
      isNumberTrigger,
      fromNumberDraft: activeFromNumberDraft,
      toNumberDraft: activeToNumberDraft,
    });
    if (!result.firstKey) {
      setFieldErrors({});
      return true;
    }
    setFieldErrors(result.errors);
    if (result.openAdvanced) setAdvancedOpen(true);
    if (result.openActionUids.length > 0) {
      setOpenActionIds((prev) => {
        const next = new Set(prev);
        for (const uid of result.openActionUids) next.add(uid);
        return next;
      });
    }
    if (tab === "runs" || (tab === "trial" && !isWide())) {
      setTabState("edit");
      if (rule && !onNewRouteRef.current) {
        void navigate({
          to: "/settings/w/$slug/p/$projectKey/automations/$automationId",
          params: { slug: workspace.slug, projectKey: project.key, automationId: rule.id },
          search: {},
          replace: true,
        });
      }
    }
    focusErrorField(result.firstKey);
    return false;
  };

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault();
    if (readOnly) return;
    if (!runValidation(true)) return;
    setConflict(null);
    const committed = commitValidNumberDrafts();
    const sentVersion = editVersionRef.current;
    const sentSnapshot = committed?.savedSnapshot ?? currentSnapshotRef.current;
    const payload = buildPayload();
    savingRef.current = true;
    try {
      if (rule) {
        const saved = await update.mutateAsync({ id: rule.id, input: payload });
        const changedWhileSaving =
          editVersionRef.current !== sentVersion || currentSnapshotRef.current !== sentSnapshot;
        if (changedWhileSaving) {
          // Keep text typed while the save was in flight; only advance revision and baseline.
          setLocalRule(saved);
          setBaseRevision(saved.revision);
          setBaseline(snapshotState(draftFromRule(saved, makeUid)));
          setConflict(null);
          toast.success(t("settings.automations.saved"));
        } else {
          applySavedRule(saved, { keepFolds: true });
          toast.success(t("settings.automations.saved"));
          if (onNewRouteRef.current) {
            allowLeaveRef.current = true;
            await navigate({
              to: "/settings/w/$slug/p/$projectKey/automations/$automationId",
              params: { slug: workspace.slug, projectKey: project.key, automationId: saved.id },
              replace: true,
            });
          }
        }
      } else {
        const created = await create.mutateAsync(payload);
        const changedWhileSaving =
          editVersionRef.current !== sentVersion || currentSnapshotRef.current !== sentSnapshot;
        if (changedWhileSaving) {
          // Stay mounted with the created rule as baseline so follow-up input is kept and saved as an update.
          queryClient.setQueryData(keys.automation(project.id, created.id), created);
          setLocalRule(created);
          setBaseRevision(created.revision);
          setBaseline(snapshotState(draftFromRule(created, makeUid)));
          setConflict(null);
          toast.success(t("settings.automations.created"));
        } else {
          allowLeaveRef.current = true;
          toast.success(t("settings.automations.created"));
          await navigate({
            to: "/settings/w/$slug/p/$projectKey/automations/$automationId",
            params: { slug: workspace.slug, projectKey: project.key, automationId: created.id },
            replace: true,
          });
        }
      }
    } catch (err) {
      if (err instanceof ApiError && err.code === "stale") {
        setConflict({
          latest: null,
          loading: false,
          error: null,
          deleted: false,
          comparing: false,
        });
        setTabState("edit");
        void fetchLatest();
        return;
      }
      revealError(err, true);
    } finally {
      savingRef.current = false;
    }
  };

  const handleTry = async () => {
    if (readOnly) return;
    if (!runValidation(false)) return;
    const committed = commitValidNumberDrafts();
    const sentTrialSnapshot = committed?.trialSnapshot ?? trialInputSnapshot;
    setTrialResult(null);
    setTrialSnapshot(null);
    if (!isWide()) {
      setTabState("trial");
      if (scrollRef.current) scrollRef.current.scrollTop = 0;
    }
    const payload = buildPayload();
    try {
      const result = await trial.mutateAsync({
        ...(rule ? { automation_id: rule.id } : {}),
        ...(payload.name ? { name: payload.name } : {}),
        enabled: payload.enabled,
        trigger: payload.trigger,
        condition: payload.condition,
        actions: payload.actions,
        after_rules: payload.after_rules,
        max_per_hour: payload.max_per_hour,
      });
      setTrialResult(result);
      setTrialSnapshot(sentTrialSnapshot);
    } catch (err) {
      revealError(err, false);
    }
  };

  const handleKeepDraft = async () => {
    const fresh = conflict?.latest ?? (await fetchLatest());
    if (!fresh) return;
    queryClient.setQueryData(keys.automation(project.id, fresh.id), fresh);
    setLocalRule(fresh);
    setBaseRevision(fresh.revision);
    setBaseline(snapshotState(draftFromRule(fresh, makeUid)));
    setConflict(null);
    update.reset();
    toast.info(t("settings.automations.conflictKept"));
  };

  const handleCompare = async () => {
    if (!conflict) return;
    setConflict({ ...conflict, comparing: true });
    if (!conflict.latest && !conflict.loading) {
      await fetchLatest();
    }
  };

  const handleReloadConfirmed = async () => {
    const fresh = conflict?.latest ?? (await fetchLatest());
    if (!fresh) {
      setConfirmDiscard(false);
      return;
    }
    queryClient.setQueryData(keys.automation(project.id, fresh.id), fresh);
    applySavedRule(fresh, { keepFolds: false });
    update.reset();
    setConfirmDiscard(false);
  };

  const handleDelete = async () => {
    if (!rule) return;
    await remove.mutateAsync(rule.id);
    allowLeaveRef.current = true;
    await navigate({ ...listPath, replace: true });
  };

  const jumpTo = (target: "when" | "if" | "then" | "advanced" | "trial") => {
    if (target === "trial") {
      if (!isWide()) {
        setTabState("trial");
        if (scrollRef.current) scrollRef.current.scrollTop = 0;
      } else {
        trialRef.current?.scrollIntoView({ behavior: "smooth", block: "nearest" });
        trialRef.current?.focus({ preventScroll: true });
      }
      return;
    }
    if (target === "if") setIfOpen(true);
    if (target === "advanced") setAdvancedOpen(true);
    setTabState("edit");
    requestAnimationFrame(() => {
      document
        .getElementById(`automation-section-${target}`)
        ?.scrollIntoView({ behavior: "smooth", block: "start" });
    });
  };

  const conditionCount = countConditions(knownCond, otherCond);
  const isReleaseTrigger = trigger.on === "release.released";
  const isPullOpenedTrigger = trigger.on === "pull.opened";
  const isNoIssueEventTrigger = isReleaseTrigger || isPullOpenedTrigger;
  const hasIssue = triggerHasIssue(trigger.on, conditionCount);
  const showConditions = !isNoIssueEventTrigger;

  // Recompute existing inline errors whenever trigger, conditions, actions, or other inputs change.
  useEffect(() => {
    setFieldErrors((prev) => {
      const keysToCheck = Object.keys(prev);
      if (keysToCheck.length === 0) return prev;
      const result = validateDraft({
        requireName: "name" in prev,
        name,
        trigger,
        hasIssue,
        actions,
        maxPerHour,
        agents,
        isNumberTrigger,
        fromNumberDraft: activeFromNumberDraft,
        toNumberDraft: activeToNumberDraft,
      });
      let changed = false;
      const next: Record<string, string> = {};
      for (const key of keysToCheck) {
        const updated = result.errors[key];
        if (updated === undefined) {
          changed = true;
        } else {
          next[key] = updated;
          if (updated !== prev[key]) changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [
    name,
    trigger,
    hasIssue,
    actions,
    maxPerHour,
    agents,
    isNumberTrigger,
    activeFromNumberDraft,
    activeToNumberDraft,
  ]);

  const effectiveCondition = useMemo(
    () => (isNoIssueEventTrigger ? {} : buildCondition(knownCond, otherCond)),
    [isNoIssueEventTrigger, knownCond, otherCond],
  );
  const effectiveActions = useMemo(
    () => actions.map((entry) => cleanAction(entry.action, hasIssue)),
    [actions, hasIssue],
  );
  const previewRule = useMemo(
    () => ({
      trigger,
      condition: effectiveCondition,
      actions: effectiveActions,
    }),
    [trigger, effectiveCondition, effectiveActions],
  );
  const previewText = useMemo(
    () => summarizeAutomation(previewRule, lookup),
    [previewRule, lookup],
  );
  const draftPayload = useMemo(
    () =>
      payloadFromState({
        name,
        enabled,
        trigger: resolvedTrigger,
        knownCond,
        otherCond,
        actions,
        afterRules,
        maxPerHour,
        includeRevision: rule !== null,
        revision: baseRevision,
      }),
    [
      name,
      enabled,
      resolvedTrigger,
      knownCond,
      otherCond,
      actions,
      afterRules,
      maxPerHour,
      baseRevision,
      rule,
    ],
  );
  const trialInputSnapshot = useMemo(
    () =>
      trialSnapshotState({
        enabled,
        trigger,
        knownCond,
        otherCond,
        actions,
        afterRules,
        maxPerHour,
        fromNumberDraft: activeFromNumberDraft,
        toNumberDraft: activeToNumberDraft,
      }),
    [
      enabled,
      trigger,
      knownCond,
      otherCond,
      actions,
      afterRules,
      maxPerHour,
      activeFromNumberDraft,
      activeToNumberDraft,
    ],
  );
  const trialOutdated =
    trialResult !== null && trialSnapshot !== null && trialInputSnapshot !== trialSnapshot;

  const willTakeOver = useMemo(() => {
    if (readOnly || !rule || rule.runs_as === account.id) return false;
    const turnedOn = enabled && !rule.enabled;
    const currentActing = canonicalJSON({
      trigger: draftPayload.trigger ?? resolvedTrigger,
      condition: draftPayload.condition ?? {},
      actions: draftPayload.actions ?? [],
      after_rules: Boolean(draftPayload.after_rules),
      max_per_hour: draftPayload.max_per_hour ?? null,
    });
    const savedActing = canonicalJSON({
      trigger: rule.trigger,
      condition: rule.condition,
      actions: rule.actions,
      after_rules: rule.after_rules,
      max_per_hour: rule.max_per_hour,
    });
    return turnedOn || currentActing !== savedActing;
  }, [readOnly, rule, account.id, enabled, draftPayload, resolvedTrigger]);

  const fieldOptions = [
    { value: "", label: t("settings.automations.field.any") },
    ...standardFields.map((f) => ({
      value: f,
      label: t(`settings.automations.field.${f}` as "settings.automations.field.status_id"),
    })),
    ...project.fields.map((f) => ({ value: `field:${f.id}`, label: f.name })),
  ];

  const activeCustomTriggerField = trigger.field?.startsWith("field:")
    ? project.fields.find((f) => `field:${f.id}` === trigger.field)
    : undefined;
  const isListTriggerField =
    trigger.field === "label_ids" ||
    trigger.field === "release_ids" ||
    activeCustomTriggerField?.type === "multi_select";
  const selectedTriggerValues = useMemo(
    () => [...(trigger.from ?? []), ...(trigger.to ?? [])],
    [trigger.from, trigger.to],
  );
  const valueOpts =
    trigger.on === "issue.changed"
      ? triggerValueOptions(trigger.field, selectedTriggerValues)
      : null;

  const syncActionsForIssueState = (nextHasIssue: boolean) => {
    if (nextHasIssue) return;
    const adapted = adaptActionsForNoIssue(actions);
    if (adapted.changed) setActions(adapted.entries);
    if (adapted.openUids.length > 0) {
      setOpenActionIds((prev) => {
        const next = new Set(prev);
        for (const uid of adapted.openUids) next.add(uid);
        return next;
      });
    }
  };

  const applyConditionChange = (
    nextKnown: Partial<Record<EditableConditionKey, string>>,
    nextOther: [string, string][],
  ) => {
    clearTransientErrors();
    setKnownCond(nextKnown);
    setOtherCond(nextOther);
    const nextCount = countConditions(nextKnown, nextOther);
    if (trigger.on === "schedule" && nextCount === 0) {
      syncActionsForIssueState(false);
    }
  };

  const removeOtherCondition = (key: string) => {
    const index = otherCond.findIndex(([k]) => k === key);
    if (index === -1) return;
    const entry = otherCond[index] as [string, string];
    setRemovedConditions((prev) => [...prev, { key: entry[0], value: entry[1], index }]);
    applyConditionChange(
      knownCond,
      otherCond.filter(([k]) => k !== key),
    );
    requestAnimationFrame(() => {
      conditionUndoRef.current?.focus({ preventScroll: true });
    });
  };

  const undoRemoveCondition = () => {
    const last = removedConditions.at(-1);
    if (!last) return;
    setRemovedConditions((prev) => prev.slice(0, -1));
    if (otherCond.some(([k]) => k === last.key)) return;
    const next = [...otherCond];
    next.splice(Math.min(last.index, next.length), 0, [last.key, last.value]);
    applyConditionChange(knownCond, next);
    requestAnimationFrame(() => {
      const target = document.getElementById(`automation-other-cond-${last.key}`);
      target?.scrollIntoView?.({ block: "nearest" });
      if (target instanceof HTMLElement) target.focus({ preventScroll: true });
    });
  };

  const moveAction = (index: number, delta: -1 | 1) => {
    clearTransientErrors();
    const next = [...actions];
    const target = index + delta;
    if (target < 0 || target >= next.length) return;
    const item = next[index] as ActionEntry;
    next[index] = next[target] as ActionEntry;
    next[target] = item;
    setActions(next);
    requestAnimationFrame(() => {
      const preferred = delta === -1 ? "up" : "down";
      const fallback = delta === -1 ? "down" : "up";
      const preferredEl = document.getElementById(`automation-action-${item.uid}-${preferred}`);
      if (preferredEl instanceof HTMLButtonElement && !preferredEl.disabled) {
        preferredEl.focus({ preventScroll: true });
        return;
      }
      const fallbackEl = document.getElementById(`automation-action-${item.uid}-${fallback}`);
      if (fallbackEl instanceof HTMLButtonElement && !fallbackEl.disabled) {
        fallbackEl.focus({ preventScroll: true });
        return;
      }
      document
        .getElementById(`automation-action-${item.uid}-toggle`)
        ?.focus({ preventScroll: true });
    });
  };

  const updateAction = (uid: string, nextAction: AutomationAction) => {
    clearTransientErrors();
    setActions((prev) =>
      prev.map((item) => (item.uid === uid ? withActionDraft(item, nextAction) : item)),
    );
  };

  const changeActionKind = (uid: string, nextKind: AutomationActionKind) => {
    clearTransientErrors();
    clearActionErrors(uid);
    setActions((prev) =>
      prev.map((item) => (item.uid === uid ? switchActionKind(item, nextKind) : item)),
    );
  };

  const updateActionDueText = (uid: string, kind: "set" | "create_issue", raw: string) => {
    clearTransientErrors();
    clearErrorKeys(`action.${uid}.due_in_days`);
    const parsed = raw.trim() === "" ? undefined : parseStrictInteger(raw);
    setActions((prev) =>
      prev.map((item) => {
        if (item.uid !== uid || item.action.do !== kind) return item;
        const nextAction = {
          ...item.action,
          due_in_days: parsed === null ? undefined : parsed,
        } as AutomationAction;
        return {
          ...withActionDraft(item, nextAction),
          dueText: { ...item.dueText, [kind]: raw },
        };
      }),
    );
  };

  const removeAction = (uid: string) => {
    const index = actions.findIndex((item) => item.uid === uid);
    if (index === -1) return;
    const entry = actions[index] as ActionEntry;
    const wasOpen = openActionIds.has(uid);
    clearTransientErrors();
    clearActionErrors(uid);
    setActions((prev) => prev.filter((item) => item.uid !== uid));
    setRemovedActions((prev) => [...prev, { entry, index, wasOpen }]);
    setOpenActionIds((prev) => {
      if (!prev.has(uid)) return prev;
      const next = new Set(prev);
      next.delete(uid);
      return next;
    });
    requestAnimationFrame(() => {
      actionUndoRef.current?.focus({ preventScroll: true });
    });
  };

  const undoRemoveAction = () => {
    const last = removedActions.at(-1);
    if (!last || actions.length >= maxActions) return;
    clearTransientErrors();
    setRemovedActions((prev) => prev.slice(0, -1));
    setActions((prev) => {
      if (prev.some((item) => item.uid === last.entry.uid) || prev.length >= maxActions) {
        return prev;
      }
      const next = [...prev];
      next.splice(Math.min(last.index, next.length), 0, last.entry);
      return next;
    });
    if (last.wasOpen) {
      setOpenActionIds((prev) => new Set(prev).add(last.entry.uid));
    }
    requestAnimationFrame(() => {
      const target = document.getElementById(`automation-action-${last.entry.uid}-toggle`);
      target?.scrollIntoView?.({ block: "nearest" });
      if (target instanceof HTMLElement) target.focus({ preventScroll: true });
    });
  };

  const addAction = () => {
    clearTransientErrors();
    const kind: AutomationActionKind = hasIssue ? "comment" : "create_issue";
    const entry = makeActionEntry(makeUid(), defaultAction(kind));
    setActions((prev) => [...prev, entry]);
    setOpenActionIds((prev) => new Set(prev).add(entry.uid));
    requestAnimationFrame(() => {
      const target = document.getElementById(`automation-action-${entry.uid}-kind`);
      target?.scrollIntoView?.({ block: "nearest" });
      if (target instanceof HTMLElement) target.focus({ preventScroll: true });
    });
  };

  const toggleActionOpen = (uid: string, open: boolean) => {
    setOpenActionIds((prev) => {
      const next = new Set(prev);
      if (open) next.add(uid);
      else next.delete(uid);
      return next;
    });
  };

  const actor = rule?.runs_as ? findUser(rule.runs_as) : undefined;
  const actorIsAccount = !rule || rule.runs_as === account.id || willTakeOver;
  const actorForHint = actorIsAccount ? account : actor;
  const actorTimeZone = actorIsAccount ? account.time_zone : rule?.runs_as_time_zone;
  const scheduleTimeHint = actorForHint
    ? actorTimeZone
      ? t("settings.automations.timeHintZone", {
          name: personName(actorForHint),
          zone: actorTimeZone,
        })
      : t("settings.automations.timeHintPerson", { name: personName(actorForHint) })
    : t("settings.automations.timeHint");
  const actorText = rule
    ? rule.runs_as
      ? t("settings.automations.actsFor", {
          name: actor ? personName(actor) : t("common.unknownUser"),
        })
      : t("settings.automations.actsForNobody")
    : null;
  const timing = rule
    ? rule.last_run_at
      ? t("settings.automations.lastRun", { when: formatRelative(rule.last_run_at) })
      : rule.next_run_at
        ? t("settings.automations.nextRun", {
            when: formatDateTimeInZone(rule.next_run_at, rule.runs_as_time_zone),
          })
        : t("settings.automations.neverRun")
    : null;

  const advancedSummary = t("settings.automations.advancedSummary", {
    after: afterRules ? t("settings.automations.on") : t("settings.automations.off"),
    limit: maxPerHour || String(defaultMaxPerHour),
  });

  const automationsCrumb = (
    <Link {...listPath} className="hover:text-foreground">
      {t("settings.page.automations")}
    </Link>
  );

  const remotelyDeleted = remoteError instanceof ApiError && remoteError.code === "not_found";

  const pageTitle = rule ? rule.name : t("settings.automations.add");
  const activeFieldLabel = trigger.field
    ? trigger.field.startsWith("field:")
      ? (activeCustomTriggerField?.name ?? trigger.field)
      : t(`settings.automations.field.${trigger.field}` as "settings.automations.field.status_id")
    : t("settings.automations.field.any");

  const validScheduleTime = trigger.time && timePattern.test(trigger.time) ? trigger.time : null;
  const scheduleHour = validScheduleTime ? validScheduleTime.slice(0, 2) : trigger.time ? "" : "09";
  const scheduleMinute = validScheduleTime
    ? validScheduleTime.slice(3, 5)
    : trigger.time
      ? ""
      : "00";

  return (
    <SettingsPage
      raw
      back
      title={pageTitle}
      crumbs={[{ id: "automations", node: automationsCrumb }]}
      actions={
        !readOnly ? (
          <>
            <Button
              type="button"
              variant="outline"
              size="sm"
              pending={trial.isPending}
              className="@4xl:hidden"
              onClick={() => void handleTry()}
            >
              <Play aria-hidden="true" className="size-3.5" />
              {t("settings.automations.try")}
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="@max-4xl:hidden"
              onClick={() => void navigate(listPath)}
            >
              {t("common.cancel")}
            </Button>
            <Button
              type="submit"
              form="automation-rule-form"
              size="sm"
              pending={saving}
              disabled={actions.length === 0}
            >
              {rule ? t("settings.automations.save") : t("settings.automations.create")}
            </Button>
          </>
        ) : undefined
      }
    >
      <h1
        data-edges=""
        className="shrink-0 break-words px-(--gutter) pt-3 pb-1 font-semibold text-lg @xl:hidden"
      >
        {pageTitle}
      </h1>
      <Tabs
        value={tab}
        onValueChange={(value) => setTab(value as AutomationTab)}
        className="flex min-h-0 flex-1 flex-col gap-0"
      >
        <div className={cn(!rule && "@4xl:hidden")}>
          <ViewLine>
            <TabsList variant="line">
              <TabsTrigger value="edit">{t("settings.automations.tab.edit")}</TabsTrigger>
              {!readOnly && (
                <TabsTrigger value="trial" className="@4xl:hidden">
                  {t("settings.automations.tab.trial")}
                  {trialResult && (
                    <span className="text-muted-foreground text-xs tabular-nums">
                      {trialResult.runs}
                    </span>
                  )}
                </TabsTrigger>
              )}
              {readOnly && (
                <TabsTrigger value="trial" className="@4xl:hidden">
                  {t("settings.automations.preview")}
                </TabsTrigger>
              )}
              {rule && <TabsTrigger value="runs">{t("settings.automations.tab.runs")}</TabsTrigger>}
            </TabsList>
          </ViewLine>
        </div>

        <div className={cn("flex min-h-0 flex-1 flex-col", tab === "runs" && "hidden")}>
          <SplitPage
            scrollRef={scrollRef}
            contentClassName={cn(tab === "trial" && "@max-4xl:hidden")}
            sideClassName={cn(tab === "edit" && "@max-4xl:hidden")}
            side={
              <aside className="grid min-w-0 grid-cols-1 gap-5">
                <section className="grid min-w-0 grid-cols-1 gap-2">
                  <h2 className="font-medium text-xs text-muted-foreground">
                    {t("settings.automations.preview")}
                  </h2>
                  <p className="break-words rounded-lg border bg-muted/30 p-3 text-sm leading-relaxed">
                    {previewText}
                  </p>
                </section>

                {!readOnly && (
                  <section
                    ref={trialRef}
                    tabIndex={-1}
                    className="grid min-w-0 grid-cols-1 gap-2 outline-none"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <h2 className="font-medium text-xs text-muted-foreground">
                        {t("settings.automations.tab.trial")}
                      </h2>
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        pending={trial.isPending}
                        className="@max-4xl:hidden"
                        onClick={() => void handleTry()}
                      >
                        <Play aria-hidden="true" className="size-3.5" />
                        {t("settings.automations.try")}
                      </Button>
                    </div>
                    {(trial.error || trialResult) && (
                      <div className="grid gap-2 rounded-lg border bg-muted/30 p-3">
                        {trial.error && <RefusalError error={trial.error} />}
                        {trialResult && (
                          <>
                            {trialOutdated && (
                              <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-[var(--tag-amber)]/50 bg-background px-2.5 py-1.5 text-xs">
                                <span className="flex items-center gap-1.5 text-[var(--tag-amber)]">
                                  <AlertTriangle aria-hidden="true" className="size-3.5 shrink-0" />
                                  <span>{t("settings.automations.trialOutdated")}</span>
                                </span>
                                <Button
                                  type="button"
                                  variant="outline"
                                  size="sm"
                                  pending={trial.isPending}
                                  onClick={() => void handleTry()}
                                >
                                  {t("settings.automations.runAgain")}
                                </Button>
                              </div>
                            )}
                            <div className={cn("grid gap-2", trialOutdated && "opacity-60")}>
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
                                        className="-mx-1 min-w-0 flex-1 truncate rounded-sm px-1 text-left underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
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
                            </div>
                          </>
                        )}
                      </div>
                    )}
                  </section>
                )}

                {rule && (
                  <section className="grid gap-2 border-t pt-4">
                    <p className="text-sm">{actorText}</p>
                    {rule.failures > 0 && (
                      <p className="text-destructive text-xs tabular-nums">
                        {t("settings.automations.failures", { count: rule.failures })}
                      </p>
                    )}
                    {rule.off_reason && (
                      <p className="flex items-start gap-1.5 break-words text-[var(--tag-amber)] text-xs">
                        <AlertTriangle aria-hidden="true" className="mt-0.5 size-3.5 shrink-0" />
                        <span>{translateDetail(rule.off_reason) ?? rule.off_reason}</span>
                      </p>
                    )}
                    <p
                      className="text-muted-foreground text-xs tabular-nums"
                      title={
                        rule.last_run_at
                          ? formatDateTime(rule.last_run_at)
                          : rule.next_run_at
                            ? formatDateTimeInZone(rule.next_run_at, rule.runs_as_time_zone)
                            : undefined
                      }
                    >
                      {timing}
                    </p>
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      className="justify-self-start"
                      onClick={() => setTab("runs")}
                    >
                      <History aria-hidden="true" className="size-3.5" />
                      {t("settings.automations.viewRuns")}
                    </Button>
                  </section>
                )}

                {rule && !readOnly && (
                  <div className="border-t pt-4">
                    <Button
                      type="button"
                      variant="destructive"
                      size="sm"
                      onClick={() => setConfirmDelete(true)}
                    >
                      <Trash2 aria-hidden="true" className="size-3.5" />
                      {t("settings.automations.delete")}
                    </Button>
                  </div>
                )}
              </aside>
            }
          >
            <form
              ref={formRef}
              id="automation-rule-form"
              noValidate
              onSubmit={(e) => void handleSubmit(e)}
              onChangeCapture={() => {
                editVersionRef.current += 1;
              }}
              className="grid min-w-0 grid-cols-1 gap-5"
            >
              {readOnly && (
                <p className="text-muted-foreground text-sm">
                  {project.archived_at !== null
                    ? t("settings.automations.archived")
                    : t("settings.automations.readOnly")}
                </p>
              )}

              {readOnly && dirty && (
                <Alert className="border-[var(--tag-amber)]/50">
                  <AlertTriangle aria-hidden="true" className="text-[var(--tag-amber)]" />
                  <AlertDescription>{t("settings.automations.readOnlyUnsaved")}</AlertDescription>
                </Alert>
              )}

              {!rule && exampleMissingBanner && (
                <Alert className="border-[var(--tag-amber)]/50">
                  <AlertTriangle aria-hidden="true" className="text-[var(--tag-amber)]" />
                  <AlertDescription>{exampleMissingBanner}</AlertDescription>
                </Alert>
              )}

              {remotelyDeleted && !conflict?.deleted && (
                <Alert className="border-[var(--tag-amber)]/50">
                  <AlertTriangle aria-hidden="true" className="text-[var(--tag-amber)]" />
                  <AlertDescription>
                    {dirty
                      ? t("settings.automations.conflictDeleted")
                      : t("settings.automations.goneHint")}
                  </AlertDescription>
                </Alert>
              )}

              {remoteError != null && !remotelyDeleted && !conflict && (
                <FormError error={remoteError} />
              )}

              {conflict && (
                <ConflictBanner
                  conflict={conflict}
                  onKeep={() => void handleKeepDraft()}
                  onCompare={() => void handleCompare()}
                  onDiscard={() => setConfirmDiscard(true)}
                />
              )}

              {saveError && !conflict && <RefusalError error={saveError} />}

              {willTakeOver && rule && (
                <Alert role="status" className="border-[var(--tag-amber)]/50">
                  <AlertTriangle aria-hidden="true" className="text-[var(--tag-amber)]" />
                  <AlertDescription>
                    {rule.runs_as
                      ? t("settings.automations.takeoverSave", {
                          old: actor ? personName(actor) : t("common.unknownUser"),
                          you: personName(account),
                        })
                      : t("settings.automations.takeoverSaveNobody", {
                          you: personName(account),
                        })}
                  </AlertDescription>
                </Alert>
              )}

              <div className="grid min-w-0 grid-cols-1 gap-3">
                {readOnly ? (
                  <div className="grid min-w-0 grid-cols-1 gap-1">
                    <span className="font-medium text-xs text-muted-foreground">
                      {t("settings.automations.name")}
                    </span>
                    <p className="break-words font-medium text-base">{name}</p>
                  </div>
                ) : (
                  <Field data-invalid={Boolean(fieldErrors.name)} className="min-w-0">
                    <FieldLabel htmlFor="automation-name">
                      {t("settings.automations.name")}
                    </FieldLabel>
                    <Textarea
                      id="automation-name"
                      rows={1}
                      aria-invalid={Boolean(fieldErrors.name)}
                      aria-describedby={fieldErrors.name ? "automation-name-error" : undefined}
                      placeholder={t("settings.automations.namePlaceholder")}
                      value={name}
                      onChange={(e) => {
                        clearTransientErrors();
                        clearErrorKeys("name");
                        setName(e.target.value.replaceAll(/[\r\n]+/g, " "));
                      }}
                      className="min-h-8 w-full min-w-0 resize-none py-1.5"
                    />
                    {fieldErrors.name && (
                      <FieldError id="automation-name-error">{fieldErrors.name}</FieldError>
                    )}
                  </Field>
                )}

                {readOnly ? (
                  <div className="flex items-center justify-between gap-4 border-y py-2 text-sm">
                    <span className="font-medium">{t("settings.automations.enabled")}</span>
                    <span>
                      {enabled ? t("settings.automations.on") : t("settings.automations.off")}
                    </span>
                  </div>
                ) : (
                  <SwitchRow
                    label={t("settings.automations.enabled")}
                    checked={enabled}
                    onChange={(next) => {
                      clearTransientErrors();
                      setEnabled(next);
                    }}
                  />
                )}
              </div>

              {actions.length > 1 && (
                <nav
                  aria-label={t("settings.automations.jump")}
                  className="flex flex-wrap items-center gap-1.5 text-xs"
                >
                  <JumpButton onClick={() => jumpTo("when")}>
                    {t("settings.automations.trigger")}
                  </JumpButton>
                  {showConditions && (
                    <JumpButton onClick={() => jumpTo("if")}>
                      {conditionCount > 0
                        ? `${t("settings.automations.condition")} (${conditionCount})`
                        : t("settings.automations.condition")}
                    </JumpButton>
                  )}
                  <JumpButton onClick={() => jumpTo("then")}>
                    {`${t("settings.automations.actions")} (${actions.length})`}
                  </JumpButton>
                  <JumpButton onClick={() => jumpTo("advanced")}>
                    {t("settings.automations.advanced")}
                  </JumpButton>
                  {!readOnly && (
                    <JumpButton onClick={() => jumpTo("trial")}>
                      {t("settings.automations.tab.trial")}
                    </JumpButton>
                  )}
                </nav>
              )}

              <section
                id="automation-section-when"
                className="grid min-w-0 grid-cols-1 gap-3 rounded-lg border p-4"
              >
                <h2 className="font-medium text-sm">{t("settings.automations.trigger")}</h2>
                {readOnly ? (
                  <ReadOnlyTrigger
                    trigger={trigger}
                    lookup={lookup}
                    fields={project.fields}
                    workspaceId={workspace.id}
                    knownIssues={knownIssues}
                  />
                ) : (
                  <>
                    <SelectField
                      label={t("settings.automations.event")}
                      value={trigger.on}
                      options={triggerOns.map((on) => ({
                        value: on,
                        label: t(
                          `settings.automations.trigger.${on}` as "settings.automations.trigger.issue.created",
                        ),
                      }))}
                      onChange={(on) => {
                        const nextOn = on as AutomationTriggerOn;
                        clearTransientErrors();
                        clearErrorKeys(
                          "trigger.time",
                          "trigger.author",
                          "trigger.from",
                          "trigger.to",
                        );
                        setFromNumberDraft("");
                        setToNumberDraft("");
                        setTrigger((prev) => ({
                          on: nextOn,
                          ...(nextOn === "schedule"
                            ? {
                                every: prev.every ?? "1d",
                                time: prev.time ?? "09:00",
                                date: prev.date,
                              }
                            : nextOn === "pull.opened"
                              ? { author: prev.author }
                              : { by: prev.by }),
                        }));
                        syncActionsForIssueState(triggerHasIssue(nextOn, conditionCount));
                      }}
                    />

                    {isReleaseTrigger && (
                      <p className="text-muted-foreground text-xs">
                        {conditionCount > 0
                          ? t("settings.automations.noIssueReleaseCondIgnored")
                          : t("settings.automations.noIssueReleaseHint")}
                      </p>
                    )}

                    {isPullOpenedTrigger && (
                      <>
                        <p className="text-muted-foreground text-xs">
                          {conditionCount > 0
                            ? t("settings.automations.noIssuePullCondIgnored")
                            : t("settings.automations.noIssuePullHint")}
                        </p>
                        <TextField
                          id="auto-trigger-author"
                          label={t("settings.automations.pullAuthor")}
                          placeholder={t("settings.automations.pullAuthorPlaceholder")}
                          description={t("settings.automations.pullAuthorHint")}
                          error={fieldErrors["trigger.author"]}
                          autoComplete="off"
                          spellCheck={false}
                          value={trigger.author ?? ""}
                          onChange={(e) => {
                            clearTransientErrors();
                            clearErrorKeys("trigger.author");
                            setTrigger({
                              ...trigger,
                              author: e.target.value || undefined,
                            });
                          }}
                        />
                      </>
                    )}

                    {trigger.on === "schedule" && !hasIssue && (
                      <p className="text-muted-foreground text-xs">
                        {t("settings.automations.noIssueHint")}
                      </p>
                    )}
                    {trigger.on === "issue.changed" && (
                      <>
                        <SelectField
                          label={t("settings.automations.field")}
                          value={trigger.field ?? ""}
                          options={fieldOptions}
                          onChange={(field) => {
                            clearTransientErrors();
                            clearErrorKeys("trigger.from", "trigger.to");
                            setFromNumberDraft("");
                            setToNumberDraft("");
                            setTrigger({
                              ...trigger,
                              field: field || undefined,
                              from: undefined,
                              to: undefined,
                            });
                          }}
                        />
                        {trigger.field && (
                          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                            {incomparable.has(trigger.field) ? (
                              <p className="text-muted-foreground text-xs sm:col-span-2">
                                {t("settings.automations.incomparableHint", {
                                  field: activeFieldLabel,
                                })}
                              </p>
                            ) : (
                              <>
                                <TriggerValueField
                                  key={`from:${draftEpoch}:${trigger.field}`}
                                  id={isNumberTrigger ? "auto-trigger-from" : undefined}
                                  label={t(
                                    isListTriggerField
                                      ? "settings.automations.fromRemoved"
                                      : "settings.automations.from",
                                  )}
                                  field={trigger.field}
                                  customField={activeCustomTriggerField}
                                  options={valueOpts}
                                  values={trigger.from ?? []}
                                  workspaceId={workspace.id}
                                  projectId={project.id}
                                  knownIssues={knownIssues}
                                  onRememberIssue={rememberIssue}
                                  numberDraft={fromNumberDraft}
                                  numberError={fieldErrors["trigger.from"]}
                                  onNumberDraftChange={(next) => {
                                    setFromNumberDraft(next);
                                    if (fieldErrors["trigger.from"]) clearErrorKeys("trigger.from");
                                  }}
                                  onNumberError={(msg) => {
                                    setFieldErrors((prev) => {
                                      if (!msg) {
                                        if (!("trigger.from" in prev)) return prev;
                                        const next = { ...prev };
                                        delete next["trigger.from"];
                                        return next;
                                      }
                                      return { ...prev, "trigger.from": msg };
                                    });
                                  }}
                                  onChange={(from) => {
                                    clearTransientErrors();
                                    clearErrorKeys("trigger.from");
                                    setTrigger({
                                      ...trigger,
                                      from: from.length > 0 ? from : undefined,
                                    });
                                  }}
                                />
                                <TriggerValueField
                                  key={`to:${draftEpoch}:${trigger.field}`}
                                  id={isNumberTrigger ? "auto-trigger-to" : undefined}
                                  label={t(
                                    isListTriggerField
                                      ? "settings.automations.toAdded"
                                      : "settings.automations.to",
                                  )}
                                  field={trigger.field}
                                  customField={activeCustomTriggerField}
                                  options={valueOpts}
                                  values={trigger.to ?? []}
                                  workspaceId={workspace.id}
                                  projectId={project.id}
                                  knownIssues={knownIssues}
                                  onRememberIssue={rememberIssue}
                                  numberDraft={toNumberDraft}
                                  numberError={fieldErrors["trigger.to"]}
                                  onNumberDraftChange={(next) => {
                                    setToNumberDraft(next);
                                    if (fieldErrors["trigger.to"]) clearErrorKeys("trigger.to");
                                  }}
                                  onNumberError={(msg) => {
                                    setFieldErrors((prev) => {
                                      if (!msg) {
                                        if (!("trigger.to" in prev)) return prev;
                                        const next = { ...prev };
                                        delete next["trigger.to"];
                                        return next;
                                      }
                                      return { ...prev, "trigger.to": msg };
                                    });
                                  }}
                                  onChange={(to) => {
                                    clearTransientErrors();
                                    clearErrorKeys("trigger.to");
                                    setTrigger({
                                      ...trigger,
                                      to: to.length > 0 ? to : undefined,
                                    });
                                  }}
                                />
                              </>
                            )}
                          </div>
                        )}
                        {!isNumberTrigger &&
                          (fieldErrors["trigger.from"] || fieldErrors["trigger.to"]) && (
                            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                              {fieldErrors["trigger.from"] ? (
                                <FieldError>{fieldErrors["trigger.from"]}</FieldError>
                              ) : (
                                <span />
                              )}
                              {fieldErrors["trigger.to"] && (
                                <FieldError>{fieldErrors["trigger.to"]}</FieldError>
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
                            label={t("settings.automations.every")}
                            hint={t("settings.automations.repeat.scheduleHint")}
                            allowStop={false}
                            value={trigger.every ?? null}
                            onChange={(every) => {
                              clearTransientErrors();
                              setTrigger({ ...trigger, every: every || "1d" });
                            }}
                            trigger={
                              <Button
                                type="button"
                                variant="outline"
                                className="justify-start font-normal"
                              >
                                <Repeat aria-hidden="true" />
                                <span className="truncate">
                                  {repeatText(trigger.every ?? null) ??
                                    t("settings.automations.every")}
                                </span>
                              </Button>
                            }
                          />
                        </Field>
                        <Field
                          aria-labelledby="auto-schedule-time-label"
                          aria-describedby={
                            fieldErrors["trigger.time"]
                              ? "auto-schedule-time-description auto-schedule-time-error"
                              : "auto-schedule-time-description"
                          }
                          data-invalid={Boolean(fieldErrors["trigger.time"])}
                        >
                          <FieldLabel id="auto-schedule-time-label" htmlFor="auto-schedule-time">
                            {t("settings.automations.time")}
                          </FieldLabel>
                          <div className="flex items-center gap-1.5 text-foreground">
                            <Choice
                              id="auto-schedule-time"
                              label={t("settings.automations.timeHour")}
                              describedBy={
                                fieldErrors["trigger.time"]
                                  ? "auto-schedule-time-description auto-schedule-time-error"
                                  : "auto-schedule-time-description"
                              }
                              value={scheduleHour}
                              options={hourOptions}
                              className="flex-1 tabular-nums"
                              onChange={(nextHour) => {
                                clearTransientErrors();
                                clearErrorKeys("trigger.time");
                                setTrigger({
                                  ...trigger,
                                  time: `${nextHour}:${scheduleMinute || "00"}`,
                                });
                              }}
                            />
                            <span aria-hidden="true" className="text-muted-foreground">
                              :
                            </span>
                            <Choice
                              label={t("settings.automations.timeMinute")}
                              describedBy={
                                fieldErrors["trigger.time"]
                                  ? "auto-schedule-time-description auto-schedule-time-error"
                                  : "auto-schedule-time-description"
                              }
                              value={scheduleMinute}
                              options={minuteOptions}
                              className="flex-1 tabular-nums"
                              onChange={(nextMinute) => {
                                clearTransientErrors();
                                clearErrorKeys("trigger.time");
                                setTrigger({
                                  ...trigger,
                                  time: `${scheduleHour || "09"}:${nextMinute}`,
                                });
                              }}
                            />
                          </div>
                          <FieldDescription id="auto-schedule-time-description">
                            {scheduleTimeHint}
                          </FieldDescription>
                          {fieldErrors["trigger.time"] && (
                            <FieldError id="auto-schedule-time-error">
                              {fieldErrors["trigger.time"]}
                            </FieldError>
                          )}
                        </Field>
                        <Field>
                          <FieldLabel>{t("settings.automations.date")}</FieldLabel>
                          <DatePicker
                            label={t("settings.automations.date")}
                            value={trigger.date ?? null}
                            onChange={(date) => {
                              clearTransientErrors();
                              setTrigger({ ...trigger, date: date ?? undefined });
                            }}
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
                        onChange={(by) => {
                          clearTransientErrors();
                          setTrigger({
                            ...trigger,
                            by: (by || undefined) as AutomationTriggerBy | undefined,
                          });
                        }}
                      />
                    )}
                  </>
                )}
              </section>

              {showConditions && (
                <section id="automation-section-if" className="rounded-lg border">
                  <Collapsible open={ifOpen} onOpenChange={setIfOpen}>
                    <CollapsibleTrigger asChild>
                      <button
                        type="button"
                        className="flex w-full items-center gap-2 rounded-lg px-4 py-3 text-left outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
                      >
                        {ifOpen ? (
                          <ChevronDown
                            aria-hidden="true"
                            className="size-4 shrink-0 text-muted-foreground"
                          />
                        ) : (
                          <ChevronRight
                            aria-hidden="true"
                            className="size-4 shrink-0 text-muted-foreground"
                          />
                        )}
                        <span className="font-medium text-sm">
                          {t("settings.automations.condition")}
                        </span>
                        <span className="ml-auto shrink-0 text-muted-foreground text-xs tabular-nums">
                          {conditionCount > 0
                            ? t("settings.automations.conditionCount", { count: conditionCount })
                            : t("settings.automations.conditionNone")}
                        </span>
                      </button>
                    </CollapsibleTrigger>
                    <CollapsibleContent>
                      <div className="grid min-w-0 grid-cols-1 gap-3 border-t p-4">
                        {readOnly ? (
                          <ReadOnlyCondition
                            knownCond={knownCond}
                            otherCond={otherCond}
                            optionsFor={conditionOptionsFor}
                            fields={project.fields}
                            lookup={lookup}
                            workspaceId={workspace.id}
                            knownIssues={knownIssues}
                          />
                        ) : (
                          <>
                            <p className="text-muted-foreground text-xs">
                              {!hasIssue
                                ? t("settings.automations.noIssueHint")
                                : t("settings.automations.conditionHint")}
                            </p>
                            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                              {editableConditionKeys.map((key) => {
                                const raw = knownCond[key] ?? "";
                                const { values, negated } = splitNegation(parseList(raw));
                                const opts = conditionOptionsFor(key);
                                const write = (nextValues: string[], nextNegated: boolean) => {
                                  applyConditionChange(
                                    {
                                      ...knownCond,
                                      [key]:
                                        nextValues.length > 0
                                          ? formatList(withNegation(nextValues, nextNegated))
                                          : undefined,
                                    },
                                    otherCond,
                                  );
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
                                <p className="font-medium text-xs">
                                  {t("settings.automations.condition.other")}
                                </p>
                                <p className="text-muted-foreground text-xs">
                                  {t("settings.automations.condition.otherHint")}
                                </p>
                                <ul className="grid gap-1">
                                  {otherCond.map(([key, value]) => {
                                    const meta = describeStoredConditionKey(key, project.fields);
                                    return (
                                      <li
                                        key={key}
                                        id={`automation-other-cond-${key}`}
                                        tabIndex={-1}
                                        className="flex items-center justify-between gap-2 rounded-md border bg-muted/40 px-2.5 py-1.5 text-xs outline-none focus-visible:ring-2 focus-visible:ring-ring"
                                      >
                                        <span
                                          className={cn(
                                            "min-w-0 break-words",
                                            meta.isUnknown && "font-mono",
                                          )}
                                        >
                                          <span className="font-medium">{meta.label}</span>
                                          <StoredConditionValue
                                            condKey={key}
                                            raw={value}
                                            fields={project.fields}
                                            lookup={lookup}
                                            workspaceId={workspace.id}
                                            knownIssues={knownIssues}
                                          />
                                        </span>
                                        <IconButton
                                          label={t("settings.removeItem", { name: meta.label })}
                                          onClick={() => removeOtherCondition(key)}
                                        >
                                          <X aria-hidden="true" />
                                        </IconButton>
                                      </li>
                                    );
                                  })}
                                </ul>
                              </div>
                            )}
                            {removedConditions.length > 0 && (
                              <div
                                role="status"
                                className="flex flex-wrap items-center justify-between gap-2 rounded-md border bg-muted/40 px-3 py-2 text-sm"
                              >
                                <span className="min-w-0 truncate text-muted-foreground">
                                  {t("settings.automations.condition.removed", {
                                    name: describeStoredConditionKey(
                                      (removedConditions.at(-1) as RemovedCondition).key,
                                      project.fields,
                                    ).label,
                                  })}
                                </span>
                                <div className="flex shrink-0 items-center gap-1">
                                  <Button
                                    ref={conditionUndoRef}
                                    type="button"
                                    variant="outline"
                                    size="sm"
                                    onClick={undoRemoveCondition}
                                  >
                                    {t("settings.automations.undo")}
                                  </Button>
                                  <IconButton
                                    label={t("common.close")}
                                    onClick={() => setRemovedConditions([])}
                                  >
                                    <X aria-hidden="true" />
                                  </IconButton>
                                </div>
                              </div>
                            )}
                          </>
                        )}
                      </div>
                    </CollapsibleContent>
                  </Collapsible>
                </section>
              )}

              <section
                id="automation-section-then"
                className="grid min-w-0 grid-cols-1 gap-3 rounded-lg border p-4"
              >
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <h2 className="font-medium text-sm">{t("settings.automations.actions")}</h2>
                    <span className="text-muted-foreground text-xs tabular-nums">
                      {actions.length}/{maxActions}
                    </span>
                    {actions.length >= maxActions && (
                      <span id="automation-actions-limit" className="text-muted-foreground text-xs">
                        {t("settings.automations.actionsLimitReached", {
                          count: actions.length,
                          max: maxActions,
                        })}
                      </span>
                    )}
                  </div>
                  {!readOnly && (
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      disabled={actions.length >= maxActions}
                      aria-describedby={
                        actions.length >= maxActions ? "automation-actions-limit" : undefined
                      }
                      onClick={addAction}
                    >
                      <Plus aria-hidden="true" className="bar-icon" />
                      {t("settings.automations.addAction")}
                    </Button>
                  )}
                </div>
                <ol className="grid min-w-0 grid-cols-1 gap-2">
                  {actions.map((entry, index) => {
                    const isOpen = openActionIds.has(entry.uid);
                    const summary = summarizeAction(
                      effectiveActions[index] ?? entry.action,
                      lookup,
                    );
                    const actionError = fieldErrors[`action.${entry.uid}`];
                    const allowedKinds = hasIssue ? actionKinds : noIssueActionKinds;
                    const kindOptions: {
                      value: AutomationActionKind;
                      label: string;
                      disabled?: boolean;
                    }[] = allowedKinds.map((kind) => ({
                      value: kind,
                      label: t(
                        `settings.automations.action.${kind}` as "settings.automations.action.set",
                      ),
                    }));
                    const currentKindUnavailable =
                      !hasIssue && !noIssueActionSet.has(entry.action.do);
                    if (currentKindUnavailable) {
                      kindOptions.push({
                        value: entry.action.do,
                        label: t("settings.automations.unavailableAction", {
                          action: t(
                            `settings.automations.action.${entry.action.do}` as "settings.automations.action.set",
                          ),
                        }),
                        disabled: true,
                      });
                    }
                    return (
                      <li
                        key={entry.uid}
                        id={`automation-action-${entry.uid}`}
                        tabIndex={-1}
                        className={cn(
                          "rounded-md border outline-none focus-visible:ring-2 focus-visible:ring-ring",
                          actionError && "border-destructive",
                        )}
                      >
                        <Collapsible
                          open={isOpen}
                          onOpenChange={(open) => toggleActionOpen(entry.uid, open)}
                        >
                          <div className="flex min-h-10 items-center gap-1 px-2 py-1">
                            <CollapsibleTrigger asChild>
                              <button
                                id={`automation-action-${entry.uid}-toggle`}
                                type="button"
                                aria-label={t(
                                  isOpen
                                    ? "settings.automations.collapseAction"
                                    : "settings.automations.expandAction",
                                  { index: index + 1 },
                                )}
                                className="flex min-w-0 flex-1 items-center gap-2 rounded-sm px-1 py-1 text-left text-sm outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
                              >
                                {isOpen ? (
                                  <ChevronDown
                                    aria-hidden="true"
                                    className="size-4 shrink-0 text-muted-foreground"
                                  />
                                ) : (
                                  <ChevronRight
                                    aria-hidden="true"
                                    className="size-4 shrink-0 text-muted-foreground"
                                  />
                                )}
                                <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
                                  {index + 1}.
                                </span>
                                <span className="min-w-0 truncate">{summary}</span>
                              </button>
                            </CollapsibleTrigger>
                            {!readOnly && actions.length > 1 && (
                              <div className="flex shrink-0 items-center gap-0.5">
                                <IconButton
                                  id={`automation-action-${entry.uid}-up`}
                                  label={t("settings.automations.moveActionUp", {
                                    index: index + 1,
                                  })}
                                  disabled={index === 0}
                                  onClick={() => moveAction(index, -1)}
                                >
                                  <ArrowUp aria-hidden="true" />
                                </IconButton>
                                <IconButton
                                  id={`automation-action-${entry.uid}-down`}
                                  label={t("settings.automations.moveActionDown", {
                                    index: index + 1,
                                  })}
                                  disabled={index === actions.length - 1}
                                  onClick={() => moveAction(index, 1)}
                                >
                                  <ArrowDown aria-hidden="true" />
                                </IconButton>
                                <IconButton
                                  label={t("settings.automations.removeActionAt", {
                                    index: index + 1,
                                  })}
                                  onClick={() => removeAction(entry.uid)}
                                >
                                  <Trash2 aria-hidden="true" />
                                </IconButton>
                              </div>
                            )}
                          </div>
                          <CollapsibleContent>
                            <div className="grid min-w-0 grid-cols-1 gap-3 border-t p-3">
                              {actionError && <FieldError>{actionError}</FieldError>}
                              {readOnly ? (
                                <ReadOnlyAction
                                  action={entry.action}
                                  hasIssue={hasIssue}
                                  lookup={lookup}
                                  labels={labels}
                                  workspaceId={workspace.id}
                                  knownIssues={knownIssues}
                                />
                              ) : (
                                <>
                                  <Choice
                                    id={`automation-action-${entry.uid}-kind`}
                                    label={t("settings.automations.actionType", {
                                      n: index + 1,
                                    })}
                                    className="w-full sm:max-w-60"
                                    value={entry.action.do}
                                    options={kindOptions}
                                    onChange={(kind) => changeActionKind(entry.uid, kind)}
                                  />
                                  <ActionEditor
                                    uid={entry.uid}
                                    action={entry.action}
                                    dueText={activeDueText(entry)}
                                    hasIssue={hasIssue}
                                    isRelease={isReleaseTrigger}
                                    isPullOpened={isPullOpenedTrigger}
                                    errors={fieldErrors}
                                    onChange={(next) => updateAction(entry.uid, next)}
                                    onDueTextChange={(kind, raw) =>
                                      updateActionDueText(entry.uid, kind, raw)
                                    }
                                    statusOptions={statusOptions}
                                    typeOptions={typeOptions}
                                    labelOptions={labelOptions}
                                    sprintOptions={sprintOptions}
                                    labels={labels}
                                    agents={activeAgents}
                                    allUsers={users}
                                    noRunnerAgentIds={noRunnerAgentIds}
                                    knownIssues={knownIssues}
                                    onRememberIssue={rememberIssue}
                                  />
                                </>
                              )}
                            </div>
                          </CollapsibleContent>
                        </Collapsible>
                      </li>
                    );
                  })}
                </ol>
                {!readOnly && removedActions.length > 0 && (
                  <div
                    role="status"
                    className="flex flex-wrap items-center justify-between gap-2 rounded-md border bg-muted/40 px-3 py-2 text-sm"
                  >
                    <span className="min-w-0 truncate text-muted-foreground">
                      {t("settings.automations.actionRemoved", {
                        name: summarizeAction(
                          cleanAction(
                            (removedActions.at(-1) as RemovedAction).entry.action,
                            hasIssue,
                          ),
                          lookup,
                        ),
                      })}
                    </span>
                    <div className="flex shrink-0 items-center gap-1">
                      <Button
                        ref={actionUndoRef}
                        type="button"
                        variant="outline"
                        size="sm"
                        disabled={actions.length >= maxActions}
                        onClick={undoRemoveAction}
                      >
                        {t("settings.automations.undo")}
                      </Button>
                      <IconButton label={t("common.close")} onClick={() => setRemovedActions([])}>
                        <X aria-hidden="true" />
                      </IconButton>
                    </div>
                  </div>
                )}
              </section>

              <section id="automation-section-advanced" className="rounded-lg border">
                <Collapsible open={advancedOpen} onOpenChange={setAdvancedOpen}>
                  <CollapsibleTrigger asChild>
                    <button
                      type="button"
                      className="flex w-full items-center gap-2 rounded-lg px-4 py-3 text-left outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
                    >
                      {advancedOpen ? (
                        <ChevronDown
                          aria-hidden="true"
                          className="size-4 shrink-0 text-muted-foreground"
                        />
                      ) : (
                        <ChevronRight
                          aria-hidden="true"
                          className="size-4 shrink-0 text-muted-foreground"
                        />
                      )}
                      <span className="font-medium text-sm">
                        {t("settings.automations.advanced")}
                      </span>
                      <span className="ml-auto truncate text-muted-foreground text-xs tabular-nums">
                        {advancedSummary}
                      </span>
                    </button>
                  </CollapsibleTrigger>
                  <CollapsibleContent>
                    <div className="grid min-w-0 grid-cols-1 gap-3 border-t p-4">
                      {readOnly ? (
                        <dl className="grid gap-2 text-sm">
                          <FactLine
                            label={t("settings.automations.afterRules")}
                            value={
                              afterRules
                                ? t("settings.automations.on")
                                : t("settings.automations.off")
                            }
                          />
                          <FactLine
                            label={t("settings.automations.maxPerHour")}
                            value={maxPerHour}
                          />
                        </dl>
                      ) : (
                        <>
                          <SwitchRow
                            label={t("settings.automations.afterRules")}
                            checked={afterRules}
                            onChange={(next) => {
                              clearTransientErrors();
                              setAfterRules(next);
                            }}
                          />
                          <TextField
                            id="automation-max-per-hour"
                            type="text"
                            inputMode="numeric"
                            autoComplete="off"
                            label={t("settings.automations.maxPerHour")}
                            description={t("settings.automations.maxPerHourHint")}
                            error={fieldErrors.maxPerHour}
                            className="tabular-nums"
                            value={maxPerHour}
                            onChange={(e) => {
                              clearTransientErrors();
                              clearErrorKeys("maxPerHour");
                              setMaxPerHour(e.target.value);
                            }}
                          />
                        </>
                      )}
                    </div>
                  </CollapsibleContent>
                </Collapsible>
              </section>

              {!readOnly && (
                <div className="flex justify-end @4xl:hidden">
                  <Button type="button" variant="outline" onClick={() => void navigate(listPath)}>
                    {t("common.cancel")}
                  </Button>
                </div>
              )}
            </form>
          </SplitPage>
        </div>

        {rule && tab === "runs" && (
          <ScrollArea>
            <Column>
              <RunsList automation={rule} />
            </Column>
          </ScrollArea>
        )}
      </Tabs>

      <ConfirmDialog
        open={blocker.status === "blocked"}
        onOpenChange={(open) => {
          if (!open && !allowLeaveRef.current && blocker.status === "blocked") blocker.reset();
        }}
        title={t("settings.automations.unsavedTitle")}
        description={t("settings.automations.unsavedHint")}
        confirmLabel={t("settings.automations.leave")}
        onConfirm={() => {
          allowLeaveRef.current = true;
          if (blocker.status === "blocked") blocker.proceed();
        }}
      />

      <ConfirmDialog
        open={confirmDiscard}
        onOpenChange={setConfirmDiscard}
        title={t("settings.automations.conflictDiscardTitle")}
        description={t("settings.automations.conflictDiscardHint")}
        confirmLabel={t("settings.automations.reload")}
        onConfirm={() => handleReloadConfirmed()}
      />

      <ConflictCompareDialog
        open={Boolean(conflict?.comparing)}
        onOpenChange={(open) => setConflict((prev) => (prev ? { ...prev, comparing: open } : null))}
        draft={draftPayload}
        draftMaxPerHour={maxPerHour}
        latest={conflict?.latest ?? null}
        loading={Boolean(conflict?.loading)}
        error={conflict?.error ?? null}
        deleted={Boolean(conflict?.deleted)}
        lookup={lookup}
        onRetry={() => void fetchLatest()}
        onKeep={() => void handleKeepDraft()}
        onDiscard={() => {
          setConflict((prev) => (prev ? { ...prev, comparing: false } : null));
          setConfirmDiscard(true);
        }}
      />

      {rule && (
        <ConfirmDialog
          open={confirmDelete}
          onOpenChange={setConfirmDelete}
          title={t("settings.deleteTitle", { name: rule.name })}
          description={t("settings.automations.deleteHint")}
          confirmLabel={t("common.delete")}
          onConfirm={() => handleDelete()}
        />
      )}
    </SettingsPage>
  );
}

function JumpButton({ onClick, children }: { onClick: () => void; children: ReactNode }) {
  return (
    <button
      type="button"
      onClick={onClick}
      className="rounded-md border px-2 py-1 text-muted-foreground outline-none hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
    >
      {children}
    </button>
  );
}

function FactLine({ label, value }: { label: string; value: ReactNode }) {
  return (
    <div className="grid grid-cols-1 gap-0.5 sm:grid-cols-[12rem_minmax(0,1fr)] sm:gap-3">
      <dt className="text-muted-foreground text-xs">{label}</dt>
      <dd className="min-w-0 whitespace-pre-wrap break-words text-sm">{value}</dd>
    </div>
  );
}

function ReadOnlyTrigger({
  trigger,
  lookup,
  fields,
  workspaceId,
  knownIssues,
}: {
  trigger: AutomationTrigger;
  lookup: AutomationLookup;
  fields: readonly CustomField[];
  workspaceId: string;
  knownIssues: Record<string, IssueChoice>;
}) {
  const byLabel =
    trigger.by === "people"
      ? t("settings.automations.by.people")
      : trigger.by === "agents"
        ? t("settings.automations.by.agents")
        : t("settings.automations.by.any");
  const customField = trigger.field?.startsWith("field:")
    ? fields.find((f) => `field:${f.id}` === trigger.field)
    : undefined;
  const isListField =
    trigger.field === "label_ids" ||
    trigger.field === "release_ids" ||
    customField?.type === "multi_select";
  const fieldName = trigger.field
    ? trigger.field.startsWith("field:")
      ? (customField?.name ?? trigger.field)
      : t(`settings.automations.field.${trigger.field}` as "settings.automations.field.status_id")
    : t("settings.automations.field.any");
  const renderTriggerValues = (values: readonly string[]) => {
    const uniqueValues = [...new Set(values)];
    return (
      <span className="inline-flex flex-wrap gap-1">
        {uniqueValues.map((raw, idx) => (
          <span key={raw}>
            {idx > 0 && ", "}
            <TriggerSingleValueText
              raw={raw}
              field={trigger.field}
              customField={customField}
              lookup={lookup}
              workspaceId={workspaceId}
              knownIssues={knownIssues}
            />
          </span>
        ))}
      </span>
    );
  };
  return (
    <dl className="grid gap-2">
      <FactLine
        label={t("settings.automations.event")}
        value={t(
          `settings.automations.trigger.${trigger.on}` as "settings.automations.trigger.issue.created",
        )}
      />
      {trigger.on === "issue.changed" && (
        <>
          <FactLine label={t("settings.automations.field")} value={fieldName} />
          {trigger.field && incomparable.has(trigger.field) ? (
            <p className="text-muted-foreground text-xs">
              {t("settings.automations.incomparableHint", { field: fieldName })}
            </p>
          ) : (
            <>
              {trigger.from && trigger.from.length > 0 && (
                <FactLine
                  label={t(
                    isListField ? "settings.automations.fromRemoved" : "settings.automations.from",
                  )}
                  value={renderTriggerValues(trigger.from)}
                />
              )}
              {trigger.to && trigger.to.length > 0 && (
                <FactLine
                  label={t(
                    isListField ? "settings.automations.toAdded" : "settings.automations.to",
                  )}
                  value={renderTriggerValues(trigger.to)}
                />
              )}
            </>
          )}
        </>
      )}
      {trigger.on === "schedule" && (
        <>
          <FactLine
            label={t("settings.automations.every")}
            value={repeatText(trigger.every ?? null) ?? trigger.every ?? "1d"}
          />
          <FactLine label={t("settings.automations.time")} value={trigger.time ?? "09:00"} />
          {trigger.date && (
            <FactLine label={t("settings.automations.date")} value={formatDay(trigger.date)} />
          )}
        </>
      )}
      {trigger.on === "pull.opened" && trigger.author && (
        <FactLine label={t("settings.automations.pullAuthor")} value={trigger.author} />
      )}
      {knowsAuthor.has(trigger.on) && (
        <FactLine label={t("settings.automations.by")} value={byLabel} />
      )}
    </dl>
  );
}

function ReadOnlyCondition({
  knownCond,
  otherCond,
  optionsFor,
  fields,
  lookup,
  workspaceId,
  knownIssues,
}: {
  knownCond: Partial<Record<EditableConditionKey, string>>;
  otherCond: [string, string][];
  optionsFor: (key: EditableConditionKey) => PickerOption[];
  fields: readonly CustomField[];
  lookup: AutomationLookup;
  workspaceId: string;
  knownIssues: Record<string, IssueChoice>;
}) {
  const knownEntries = editableConditionKeys.filter((k) => Boolean(knownCond[k]));
  if (knownEntries.length === 0 && otherCond.length === 0) {
    return (
      <p className="text-muted-foreground text-sm">{t("settings.automations.conditionNone")}</p>
    );
  }
  return (
    <dl className="grid gap-2">
      {knownEntries.map((key) => {
        const raw = knownCond[key] ?? "";
        const { values, negated } = splitNegation(parseList(raw));
        const opts = optionsFor(key);
        const text = values.map((v) => opts.find((o) => o.value === v)?.label ?? v).join(", ");
        return (
          <FactLine
            key={key}
            label={t(
              `settings.automations.condition.${key}` as "settings.automations.condition.status_id",
            )}
            value={
              <span className="inline-flex flex-wrap items-center gap-1.5">
                {negated && (
                  <Badge
                    variant="outline"
                    className="border-[var(--tag-amber)]/60 bg-[var(--tag-amber)]/10 text-foreground"
                  >
                    {t("settings.automations.condition.not")}
                  </Badge>
                )}
                <span>{text}</span>
              </span>
            }
          />
        );
      })}
      {otherCond.map(([key, value]) => {
        const meta = describeStoredConditionKey(key, fields);
        return (
          <FactLine
            key={key}
            label={meta.label}
            value={
              <span className={cn(meta.isUnknown && "font-mono text-xs")}>
                <StoredConditionValue
                  condKey={key}
                  raw={value}
                  fields={fields}
                  lookup={lookup}
                  workspaceId={workspaceId}
                  knownIssues={knownIssues}
                />
              </span>
            }
          />
        );
      })}
    </dl>
  );
}

function ReadOnlyAction({
  action,
  hasIssue,
  lookup,
  labels,
  workspaceId,
  knownIssues,
}: {
  action: AutomationAction;
  hasIssue: boolean;
  lookup: AutomationLookup;
  labels: Label[];
  workspaceId: string;
  knownIssues: Record<string, IssueChoice>;
}) {
  const nameOf = (items: { id: string; name: string }[] | undefined, id: string) => {
    if (id === "none") return t("settings.automations.condition.none");
    return items?.find((it) => it.id === id)?.name ?? id;
  };
  const userName = (id: string) => {
    if (id === "none") return t("settings.automations.condition.none");
    const found = lookup.users?.find((u) => u.id === id);
    return found ? personName(found) : id;
  };
  const labelChips = (ids: string[]) => (
    <div className="flex flex-wrap gap-1.5">
      {ids.map((id) => {
        const found = labels.find((l) => l.id === id);
        return found ? <LabelBadge key={id} label={found} /> : <span key={id}>{id}</span>;
      })}
    </div>
  );

  return (
    <dl className="grid gap-2">
      <FactLine
        label={t("settings.automations.actions")}
        value={t(`settings.automations.action.${action.do}` as "settings.automations.action.set")}
      />
      {action.do === "set" && (
        <>
          {action.status_id && (
            <FactLine
              label={t("settings.automations.field.status_id")}
              value={nameOf(lookup.statuses, action.status_id)}
            />
          )}
          {action.type_id && (
            <FactLine
              label={t("settings.automations.field.type_id")}
              value={nameOf(lookup.types, action.type_id)}
            />
          )}
          {action.priority && (
            <FactLine
              label={t("settings.automations.field.priority")}
              value={t(`common.priority.${action.priority as Priority}`)}
            />
          )}
          {action.sprint_id && (
            <FactLine
              label={t("settings.automations.field.sprint_id")}
              value={nameOf(lookup.sprints, action.sprint_id)}
            />
          )}
          {action.assignee_id && (
            <FactLine
              label={t("settings.automations.field.assignee_id")}
              value={userName(action.assignee_id)}
            />
          )}
          {action.due_in_days !== undefined && (
            <FactLine label={t("settings.automations.set.dueInDays")} value={action.due_in_days} />
          )}
          {action.add_label_ids && action.add_label_ids.length > 0 && (
            <FactLine
              label={t("settings.automations.set.addLabels")}
              value={labelChips(action.add_label_ids)}
            />
          )}
          {action.remove_label_ids && action.remove_label_ids.length > 0 && (
            <FactLine
              label={t("settings.automations.set.removeLabels")}
              value={labelChips(action.remove_label_ids)}
            />
          )}
        </>
      )}
      {action.do === "comment" && (
        <FactLine label={t("settings.automations.comment.text")} value={action.text} />
      )}
      {action.do === "create_issue" && (
        <>
          <FactLine label={t("settings.automations.create.title")} value={action.title} />
          {action.description && (
            <FactLine
              label={t("settings.automations.create.description")}
              value={action.description}
            />
          )}
          {hasIssue && action.child && (
            <FactLine
              label={t("settings.automations.create.child")}
              value={t("settings.automations.on")}
            />
          )}
          {action.status_id && (
            <FactLine
              label={t("settings.automations.field.status_id")}
              value={nameOf(lookup.statuses, action.status_id)}
            />
          )}
          {action.type_id && (
            <FactLine
              label={t("settings.automations.field.type_id")}
              value={nameOf(lookup.types, action.type_id)}
            />
          )}
          {action.priority && (
            <FactLine
              label={t("settings.automations.field.priority")}
              value={t(`common.priority.${action.priority as Priority}`)}
            />
          )}
          {action.sprint_id && (
            <FactLine
              label={t("settings.automations.field.sprint_id")}
              value={nameOf(lookup.sprints, action.sprint_id)}
            />
          )}
          {action.assignee_id && (
            <FactLine
              label={t("settings.automations.field.assignee_id")}
              value={userName(action.assignee_id)}
            />
          )}
          {action.due_in_days !== undefined && (
            <FactLine label={t("settings.automations.set.dueInDays")} value={action.due_in_days} />
          )}
          {action.add_label_ids && action.add_label_ids.length > 0 && (
            <FactLine
              label={t("settings.automations.set.addLabels")}
              value={labelChips(action.add_label_ids)}
            />
          )}
        </>
      )}
      {action.do === "link" && (
        <>
          <FactLine
            label={t("settings.automations.link.kind")}
            value={t(`issues.links.${action.kind}`)}
          />
          <FactLine
            label={t("settings.automations.link.issue")}
            value={
              <IssueRefText
                workspaceId={workspaceId}
                issueRef={action.issue_id}
                knownIssues={knownIssues}
              />
            }
          />
        </>
      )}
      {action.do === "notify" && (
        <>
          <FactLine
            label={t("settings.automations.notify.to")}
            value={action.to
              .map((item) => {
                if (item === "assignee") return t("settings.automations.notify.assignee");
                if (item === "reporter") return t("settings.automations.notify.reporter");
                if (item === "managers") return t("settings.automations.notify.managers");
                return userName(item);
              })
              .join(", ")}
          />
          <FactLine label={t("settings.automations.notify.text")} value={action.text} />
        </>
      )}
      {action.do === "start_agent" && (
        <>
          <FactLine
            label={t("settings.automations.agent.who")}
            value={
              action.agent_id === "assignee"
                ? t("settings.automations.agent.assignee")
                : userName(action.agent_id)
            }
          />
          {action.text && (
            <FactLine label={t("settings.automations.agent.text")} value={action.text} />
          )}
        </>
      )}
    </dl>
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
  uid,
  action,
  dueText,
  hasIssue,
  isRelease,
  isPullOpened,
  errors,
  onChange,
  onDueTextChange,
  statusOptions,
  typeOptions,
  labelOptions,
  sprintOptions,
  labels,
  agents,
  allUsers,
  noRunnerAgentIds,
  knownIssues,
  onRememberIssue,
}: {
  uid: string;
  action: AutomationAction;
  dueText: string;
  hasIssue: boolean;
  isRelease: boolean;
  isPullOpened: boolean;
  errors: Record<string, string>;
  onChange: (next: AutomationAction) => void;
  onDueTextChange: (kind: "set" | "create_issue", raw: string) => void;
  statusOptions: PickerOption[];
  typeOptions: PickerOption[];
  labelOptions: PickerOption[];
  sprintOptions: PickerOption[];
  labels: Label[];
  agents: MemberUser[];
  allUsers: MemberUser[];
  noRunnerAgentIds: Set<string>;
  knownIssues: Record<string, IssueChoice>;
  onRememberIssue: (choice: IssueChoice) => void;
}) {
  const workspace = useWorkspace();
  const project = useProject();
  const findUser = useFindUser(workspace.id);
  const textPlaceholderHint = t("settings.automations.placeholdersHint", {
    vars: hasIssue ? "{{key}}, {{date}}" : "{{date}}",
  });
  const titlePlaceholderHint = hasIssue
    ? t("settings.automations.placeholdersTitleHint", { vars: "{{key}}, {{date}}, {{title}}" })
    : t("settings.automations.placeholdersHint", { vars: "{{date}}" });
  const fieldId = (suffix: string) => `automation-action-${uid}-${suffix}`;
  const fieldErr = (suffix: string) => errors[`action.${uid}.${suffix}`];
  const agentOptions = useMemo(() => {
    const options: PickerOption[] = [
      { value: "assignee", label: t("settings.automations.agent.assignee") },
    ];
    const seen = new Set<string>(["assignee"]);
    for (const agent of agents) {
      seen.add(agent.id);
      const name = personName(agent);
      options.push({
        value: agent.id,
        label: noRunnerAgentIds.has(agent.id)
          ? t("settings.automations.agent.noRunner", { name })
          : name,
      });
    }
    if (action.do === "start_agent" && action.agent_id && !seen.has(action.agent_id)) {
      const stored =
        allUsers.find((user) => user.id === action.agent_id) ?? findUser(action.agent_id);
      const name = stored ? personName(stored) : t("common.unknownUser");
      const label =
        stored && "disabled_at" in stored && stored.disabled_at !== null
          ? t("settings.automations.agent.disabled", { name })
          : noRunnerAgentIds.has(action.agent_id)
            ? t("settings.automations.agent.noRunner", { name })
            : name;
      options.push({ value: action.agent_id, label });
    }
    return options;
  }, [agents, allUsers, action, findUser, noRunnerAgentIds]);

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
          <Field>
            <FieldLabel htmlFor={fieldId("assignee_id")}>
              {t("settings.automations.field.assignee_id")}
            </FieldLabel>
            <UserPicker
              id={fieldId("assignee_id")}
              workspaceId={workspace.id}
              label={t("settings.automations.field.assignee_id")}
              value={
                action.assignee_id && action.assignee_id !== "none" ? action.assignee_id : null
              }
              noneLabel={t("settings.automations.set.keep")}
              extraOptions={[{ value: "none", label: t("common.userPicker.unassigned") }]}
              extraValue={action.assignee_id === "none" ? "none" : null}
              onSelectExtra={() => onChange({ ...action, assignee_id: "none" })}
              filter={(user) => user.kind !== "agent"}
              onChange={(assignee_id) =>
                onChange({ ...action, assignee_id: assignee_id ?? undefined })
              }
              className="w-full"
            />
          </Field>
          <TextField
            id={fieldId("due_in_days")}
            type="text"
            inputMode="numeric"
            autoComplete="off"
            label={t("settings.automations.set.dueInDays")}
            description={t("settings.automations.set.dueInDaysHint")}
            error={fieldErr("due_in_days")}
            className="tabular-nums"
            value={dueText}
            onChange={(e) => onDueTextChange("set", e.target.value)}
          />
          <div className="grid min-w-0 content-start gap-2">
            <MultiValueField
              label={t("settings.automations.set.addLabels")}
              emptyLabel={t("settings.automations.set.labelsNone")}
              options={labelOptions}
              values={action.add_label_ids ?? []}
              onChange={(add_label_ids) =>
                onChange({
                  ...action,
                  add_label_ids: add_label_ids.length > 0 ? add_label_ids : undefined,
                })
              }
            />
            <LabelChips
              ids={action.add_label_ids}
              labels={labels}
              onRemove={(id) => {
                const next = action.add_label_ids?.filter((item) => item !== id) ?? [];
                onChange({ ...action, add_label_ids: next.length > 0 ? next : undefined });
              }}
            />
          </div>
          <div className="grid min-w-0 content-start gap-2">
            <MultiValueField
              label={t("settings.automations.set.removeLabels")}
              emptyLabel={t("settings.automations.set.labelsNone")}
              options={labelOptions}
              values={action.remove_label_ids ?? []}
              onChange={(remove_label_ids) =>
                onChange({
                  ...action,
                  remove_label_ids: remove_label_ids.length > 0 ? remove_label_ids : undefined,
                })
              }
            />
            <LabelChips
              ids={action.remove_label_ids}
              labels={labels}
              onRemove={(id) => {
                const next = action.remove_label_ids?.filter((item) => item !== id) ?? [];
                onChange({ ...action, remove_label_ids: next.length > 0 ? next : undefined });
              }}
            />
          </div>
        </div>
      );
    case "comment":
      return (
        <TextAreaField
          id={fieldId("text")}
          label={t("settings.automations.comment.text")}
          description={textPlaceholderHint}
          error={fieldErr("text")}
          value={action.text}
          onChange={(e) => onChange({ ...action, text: e.target.value })}
        />
      );
    case "create_issue":
      return (
        <div className="grid gap-3">
          <TextField
            id={fieldId("title")}
            label={t("settings.automations.create.title")}
            description={titlePlaceholderHint}
            error={fieldErr("title")}
            value={action.title}
            onChange={(e) => onChange({ ...action, title: e.target.value })}
          />
          <TextAreaField
            id={fieldId("description")}
            label={t("settings.automations.create.description")}
            description={textPlaceholderHint}
            error={fieldErr("description")}
            value={action.description ?? ""}
            onChange={(e) => onChange({ ...action, description: e.target.value || undefined })}
          />
          {hasIssue && (
            <CheckRow
              label={t("settings.automations.create.child")}
              checked={Boolean(action.child)}
              onChange={(child) => onChange({ ...action, child: child || undefined })}
            />
          )}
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
              <FieldLabel htmlFor={fieldId("assignee_id")}>
                {t("settings.automations.field.assignee_id")}
              </FieldLabel>
              <UserPicker
                id={fieldId("assignee_id")}
                workspaceId={workspace.id}
                label={t("settings.automations.field.assignee_id")}
                value={action.assignee_id ?? null}
                onChange={(assignee_id) =>
                  onChange({ ...action, assignee_id: assignee_id ?? undefined })
                }
                className="w-full"
              />
              {action.assignee_id && noRunnerAgentIds.has(action.assignee_id) && (
                <FieldDescription>{t("settings.automations.agent.noRunnerHint")}</FieldDescription>
              )}
            </Field>
            <TextField
              id={fieldId("due_in_days")}
              type="text"
              inputMode="numeric"
              autoComplete="off"
              label={t("settings.automations.set.dueInDays")}
              description={t("settings.automations.set.dueInDaysHint")}
              error={fieldErr("due_in_days")}
              className="tabular-nums"
              value={dueText}
              onChange={(e) => onDueTextChange("create_issue", e.target.value)}
            />
          </div>
          <div className="grid min-w-0 content-start gap-2">
            <MultiValueField
              label={t("settings.automations.set.addLabels")}
              emptyLabel={t("settings.automations.create.labelsNone")}
              options={labelOptions}
              values={action.add_label_ids ?? []}
              onChange={(add_label_ids) =>
                onChange({
                  ...action,
                  add_label_ids: add_label_ids.length > 0 ? add_label_ids : undefined,
                })
              }
            />
            <LabelChips
              ids={action.add_label_ids}
              labels={labels}
              onRemove={(id) => {
                const next = action.add_label_ids?.filter((item) => item !== id) ?? [];
                onChange({ ...action, add_label_ids: next.length > 0 ? next : undefined });
              }}
            />
          </div>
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
          <LinkIssueField
            id={fieldId("issue_id")}
            workspaceId={workspace.id}
            projectId={project.id}
            value={action.issue_id}
            error={fieldErr("issue_id")}
            knownIssues={knownIssues}
            onRememberIssue={onRememberIssue}
            onChange={(issue_id) => onChange({ ...action, issue_id })}
          />
        </div>
      );
    case "notify": {
      const specials: { value: string; label: string }[] = [
        ...(hasIssue
          ? [
              { value: "assignee", label: t("settings.automations.notify.assignee") },
              { value: "reporter", label: t("settings.automations.notify.reporter") },
            ]
          : []),
        { value: "managers", label: t("settings.automations.notify.managers") },
      ];
      const shownSpecials = new Set(specials.map((item) => item.value));
      const extraChips = action.to.filter((id) => !shownSpecials.has(id));
      const toError = fieldErr("to");
      const toggleTo = (value: string) => {
        const exists = action.to.includes(value);
        onChange({
          ...action,
          to: exists ? action.to.filter((item) => item !== value) : [...action.to, value],
        });
      };
      const chipLabel = (id: string) => {
        if (id === "assignee") return t("settings.automations.notify.assignee");
        if (id === "reporter") return t("settings.automations.notify.reporter");
        const found = findUser(id);
        return found ? personName(found) : t("common.unknownUser");
      };
      return (
        <div className="grid gap-3">
          <Field
            id={fieldId("to")}
            tabIndex={-1}
            data-invalid={Boolean(toError)}
            aria-describedby={toError ? `${fieldId("to")}-error` : undefined}
            className="grid gap-2 outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <FieldLabel>{t("settings.automations.notify.to")}</FieldLabel>
            <div className="flex flex-wrap gap-2 text-foreground">
              {specials.map((item) => (
                <Button
                  key={item.value}
                  type="button"
                  size="sm"
                  variant="outline"
                  aria-pressed={action.to.includes(item.value)}
                  className="font-normal aria-pressed:chosen"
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
            {extraChips.length > 0 && (
              <div className="flex flex-wrap gap-1.5 text-foreground">
                {extraChips.map((id) => {
                  const label = chipLabel(id);
                  const invalidRecipient = !hasIssue && (id === "assignee" || id === "reporter");
                  return (
                    <Badge
                      key={id}
                      variant={invalidRecipient ? "destructive" : "outline"}
                      className="max-w-52 gap-1 pr-1 font-normal"
                    >
                      <span className="truncate">
                        {invalidRecipient
                          ? t("settings.automations.unavailableAction", { action: label })
                          : label}
                      </span>
                      <button
                        type="button"
                        aria-label={t("settings.removeItem", { name: label })}
                        onClick={() => toggleTo(id)}
                        className="rounded-sm p-0.5 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                      >
                        <X aria-hidden="true" className="size-3" />
                      </button>
                    </Badge>
                  );
                })}
              </div>
            )}
            {toError && <FieldError id={`${fieldId("to")}-error`}>{toError}</FieldError>}
            {!hasIssue &&
              !toError &&
              extraChips.some((id) => id === "assignee" || id === "reporter") && (
                <FieldError>
                  {t(
                    isRelease
                      ? "settings.automations.error.notifyIssueRecipientRelease"
                      : isPullOpened
                        ? "settings.automations.error.notifyIssueRecipientPull"
                        : "settings.automations.error.notifyIssueRecipientSchedule",
                  )}
                </FieldError>
              )}
          </Field>
          <TextAreaField
            id={fieldId("text")}
            label={t("settings.automations.notify.text")}
            description={textPlaceholderHint}
            error={fieldErr("text")}
            value={action.text}
            onChange={(e) => onChange({ ...action, text: e.target.value })}
          />
        </div>
      );
    }
    case "start_agent": {
      const selectedNoRunner =
        action.agent_id !== "assignee" && noRunnerAgentIds.has(action.agent_id);
      return (
        <div className="grid gap-3">
          <Field data-invalid={Boolean(fieldErr("agent_id"))}>
            <FieldLabel htmlFor={fieldId("agent_id")}>
              {t("settings.automations.agent.who")}
            </FieldLabel>
            <Choice
              id={fieldId("agent_id")}
              className="w-full"
              value={action.agent_id}
              options={agentOptions}
              onChange={(agent_id) => onChange({ ...action, agent_id })}
            />
            {selectedNoRunner && (
              <FieldDescription>{t("settings.automations.agent.noRunnerHint")}</FieldDescription>
            )}
            {fieldErr("agent_id") && (
              <FieldError id={`${fieldId("agent_id")}-error`}>{fieldErr("agent_id")}</FieldError>
            )}
          </Field>
          <TextAreaField
            id={fieldId("text")}
            label={t("settings.automations.agent.text")}
            description={textPlaceholderHint}
            error={fieldErr("text")}
            value={action.text ?? ""}
            onChange={(e) => onChange({ ...action, text: e.target.value || undefined })}
          />
        </div>
      );
    }
  }
}

function LabelChips({
  ids,
  labels,
  onRemove,
}: {
  ids: readonly string[] | undefined;
  labels: readonly Label[];
  onRemove: (id: string) => void;
}) {
  if (!ids || ids.length === 0) return null;
  return (
    <div className="flex flex-wrap gap-1.5">
      {ids.map((id) => {
        const found = labels.find((l) => l.id === id);
        return found ? (
          <LabelBadge key={id} label={found} onRemove={() => onRemove(id)} />
        ) : (
          <Badge key={id} variant="outline" className="max-w-40 gap-1 pr-1 font-normal">
            <span className="truncate">{id}</span>
            <button
              type="button"
              aria-label={t("settings.removeItem", { name: id })}
              onClick={() => onRemove(id)}
              className="rounded-sm p-0.5 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              <X aria-hidden="true" className="size-3" />
            </button>
          </Badge>
        );
      })}
    </div>
  );
}

function useIssueRef(
  workspaceId: string,
  issueRef: string | undefined,
  knownIssues: Record<string, IssueChoice>,
) {
  const cached = issueRef ? knownIssues[issueRef] : undefined;
  const issue = useIssue(workspaceId, issueRef && !cached ? issueRef : undefined);
  return cached ?? issue.data;
}

function IssueRefText({
  workspaceId,
  issueRef,
  knownIssues,
}: {
  workspaceId: string;
  issueRef: string;
  knownIssues: Record<string, IssueChoice>;
}) {
  const found = useIssueRef(workspaceId, issueRef, knownIssues);
  if (!found) return <span className="tabular-nums">{issueRef}</span>;
  return (
    <span className="inline-flex min-w-0 items-center gap-1.5">
      <span className="shrink-0 text-muted-foreground text-xs tabular-nums">{found.key}</span>
      <span className="truncate">{found.title}</span>
    </span>
  );
}

function LinkIssueField({
  id,
  workspaceId,
  projectId,
  value,
  error,
  knownIssues,
  onRememberIssue,
  onChange,
}: {
  id: string;
  workspaceId: string;
  projectId: string;
  value: string;
  error?: string;
  knownIssues: Record<string, IssueChoice>;
  onRememberIssue: (choice: IssueChoice) => void;
  onChange: (issueId: string) => void;
}) {
  const found = useIssueRef(workspaceId, value || undefined, knownIssues);
  const labelText = found
    ? `${found.key} ${found.title}`
    : value || t("settings.automations.link.choose");

  return (
    <Field data-invalid={Boolean(error)}>
      <FieldLabel htmlFor={id}>{t("settings.automations.link.issue")}</FieldLabel>
      <div className="flex min-w-0 items-center gap-1.5 text-foreground">
        <IssuePicker
          label={t("settings.automations.link.choose")}
          query={{ project_id: [projectId] }}
          onSelect={(chosen) => {
            if (!chosen) return;
            onRememberIssue(chosen);
            onChange(chosen.key);
          }}
          trigger={
            <Button
              id={id}
              type="button"
              variant="outline"
              aria-invalid={Boolean(error)}
              aria-describedby={error ? `${id}-error` : undefined}
              aria-label={`${t("settings.automations.link.issue")}: ${labelText}`}
              className={cn(
                "min-w-0 flex-1 justify-between font-normal",
                !value && "text-muted-foreground",
              )}
            >
              {found ? (
                <span className="flex min-w-0 items-center gap-1.5">
                  <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
                    {found.key}
                  </span>
                  <span className="truncate">{found.title}</span>
                </span>
              ) : (
                <span className="truncate">{value || t("settings.automations.link.choose")}</span>
              )}
              <ChevronsUpDown aria-hidden="true" className="size-3.5 shrink-0 opacity-60" />
            </Button>
          }
        />
        {value && (
          <IconButton label={t("common.clear")} onClick={() => onChange("")}>
            <X aria-hidden="true" />
          </IconButton>
        )}
      </div>
      {error && <FieldError id={`${id}-error`}>{error}</FieldError>}
    </Field>
  );
}

function TriggerValueField({
  id,
  label,
  field,
  customField,
  options,
  values,
  workspaceId,
  projectId,
  knownIssues,
  onRememberIssue,
  numberDraft,
  numberError,
  onNumberDraftChange,
  onNumberError,
  onChange,
}: {
  id?: string;
  label: string;
  field: string;
  customField?: CustomField;
  options: PickerOption[] | null;
  values: string[];
  workspaceId: string;
  projectId: string;
  knownIssues: Record<string, IssueChoice>;
  onRememberIssue: (choice: IssueChoice) => void;
  numberDraft?: string;
  numberError?: string;
  onNumberDraftChange?: (next: string) => void;
  onNumberError?: (error: string | null) => void;
  onChange: (next: string[]) => void;
}) {
  const generatedId = useId();
  if (options) {
    return <MultiValueField label={label} options={options} values={values} onChange={onChange} />;
  }
  if (field === "assignee_id" || customField?.type === "user") {
    return (
      <Field>
        <FieldLabel htmlFor={generatedId}>{label}</FieldLabel>
        <MultiUserPicker
          id={generatedId}
          workspaceId={workspaceId}
          label={label}
          emptyLabel={t("settings.automations.condition.any")}
          noneValue="none"
          noneLabel={t("settings.automations.value.empty")}
          values={values}
          onChange={onChange}
          className="w-full"
        />
      </Field>
    );
  }
  if (field === "parent_id") {
    return (
      <IssueMultiField
        label={label}
        workspaceId={workspaceId}
        projectId={projectId}
        values={values}
        knownIssues={knownIssues}
        onRememberIssue={onRememberIssue}
        onChange={onChange}
      />
    );
  }
  if (field === "start_date" || field === "due_date" || customField?.type === "date") {
    return <DateMultiField label={label} values={values} onChange={onChange} />;
  }
  if (field === "estimate" || customField?.type === "number") {
    return (
      <NumberMultiField
        id={id}
        label={label}
        values={values}
        draft={numberDraft ?? ""}
        error={numberError}
        onDraftChange={onNumberDraftChange ?? (() => {})}
        onError={onNumberError ?? (() => {})}
        onChange={onChange}
      />
    );
  }
  return <ValuesField label={label} values={values} onChange={onChange} />;
}

function EmptyToggleButton({
  pressed,
  onToggle,
  buttonRef,
}: {
  pressed: boolean;
  onToggle: () => void;
  buttonRef?: React.RefObject<HTMLButtonElement | null>;
}) {
  return (
    <Button
      ref={buttonRef}
      type="button"
      variant="outline"
      aria-pressed={pressed}
      onClick={onToggle}
      className="shrink-0 font-normal aria-pressed:chosen"
    >
      {t("settings.automations.value.empty")}
    </Button>
  );
}

function ValueChips({
  values,
  renderLabel,
  onRemove,
  labelText,
}: {
  values: readonly string[];
  renderLabel: (value: string) => ReactNode;
  labelText: (value: string) => string;
  onRemove: (value: string) => void;
}) {
  if (values.length === 0) return null;
  return (
    <div className="flex flex-wrap gap-1.5 text-foreground">
      {values.map((value) => (
        <Badge key={value} variant="outline" className="max-w-full gap-1 pr-1 font-normal">
          <span className="truncate">{renderLabel(value)}</span>
          <button
            type="button"
            aria-label={t("settings.removeItem", { name: labelText(value) })}
            onClick={() => onRemove(value)}
            className="rounded-sm p-0.5 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <X aria-hidden="true" className="size-3" />
          </button>
        </Badge>
      ))}
    </div>
  );
}

function IssueValueChip({
  workspaceId,
  issueRef,
  knownIssues,
  onRemove,
}: {
  workspaceId: string;
  issueRef: string;
  knownIssues: Record<string, IssueChoice>;
  onRemove: () => void;
}) {
  const found = useIssueRef(workspaceId, issueRef, knownIssues);
  const removeName = found ? `${found.key} ${found.title}` : issueRef;
  return (
    <Badge variant="outline" className="max-w-full gap-1 pr-1 font-normal">
      <span className="truncate">
        {found ? (
          <span className="inline-flex min-w-0 items-center gap-1.5">
            <span className="shrink-0 text-muted-foreground text-xs tabular-nums">{found.key}</span>
            <span className="truncate">{found.title}</span>
          </span>
        ) : (
          <span className="tabular-nums">{issueRef}</span>
        )}
      </span>
      <button
        type="button"
        aria-label={t("settings.removeItem", { name: removeName })}
        onClick={onRemove}
        className="rounded-sm p-0.5 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        <X aria-hidden="true" className="size-3" />
      </button>
    </Badge>
  );
}

function IssueMultiField({
  label,
  workspaceId,
  projectId,
  values,
  knownIssues,
  onRememberIssue,
  onChange,
}: {
  label: string;
  workspaceId: string;
  projectId: string;
  values: string[];
  knownIssues: Record<string, IssueChoice>;
  onRememberIssue: (choice: IssueChoice) => void;
  onChange: (next: string[]) => void;
}) {
  const id = useId();
  const emptyLabel = t("settings.automations.value.empty");
  const excludeIds = values.filter((item) => item !== "none");
  const toggle = (item: string) => {
    onChange(
      values.includes(item) ? values.filter((existing) => existing !== item) : [...values, item],
    );
  };
  return (
    <Field>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <IssuePicker
        label={label}
        query={{ project_id: [projectId] }}
        exclude={excludeIds}
        noneLabel={emptyLabel}
        onSelect={(chosen) => {
          if (!chosen) {
            if (!values.includes("none")) onChange([...values, "none"]);
            return;
          }
          onRememberIssue(chosen);
          if (!values.includes(chosen.id)) onChange([...values, chosen.id]);
        }}
        trigger={
          <Button
            id={id}
            type="button"
            variant="outline"
            className="w-full justify-between font-normal text-muted-foreground"
          >
            <span className="truncate">{t("settings.automations.link.choose")}</span>
            <ChevronsUpDown aria-hidden="true" className="size-3.5 shrink-0 opacity-60" />
          </Button>
        }
      />
      {values.length > 0 && (
        <div className="flex flex-wrap gap-1.5 text-foreground">
          {values.map((item) =>
            item === "none" ? (
              <Badge key={item} variant="outline" className="max-w-full gap-1 pr-1 font-normal">
                <span className="truncate">{emptyLabel}</span>
                <button
                  type="button"
                  aria-label={t("settings.removeItem", { name: emptyLabel })}
                  onClick={() => toggle(item)}
                  className="rounded-sm p-0.5 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                  <X aria-hidden="true" className="size-3" />
                </button>
              </Badge>
            ) : (
              <IssueValueChip
                key={item}
                workspaceId={workspaceId}
                issueRef={item}
                knownIssues={knownIssues}
                onRemove={() => toggle(item)}
              />
            ),
          )}
        </div>
      )}
    </Field>
  );
}

function DateMultiField({
  label,
  values,
  onChange,
}: {
  label: string;
  values: string[];
  onChange: (next: string[]) => void;
}) {
  const id = useId();
  const hasEmpty = values.includes("none");
  const emptyLabel = t("settings.automations.value.empty");
  const toggle = (item: string) => {
    onChange(
      values.includes(item) ? values.filter((existing) => existing !== item) : [...values, item],
    );
  };
  return (
    <Field>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <div className="flex min-w-0 items-center gap-2">
        <DatePicker
          label={label}
          value={null}
          clearable={false}
          onChange={(day) => {
            if (day && !values.includes(day)) onChange([...values, day]);
          }}
          trigger={
            <Button
              id={id}
              type="button"
              variant="outline"
              className="min-w-0 flex-1 justify-start font-normal text-muted-foreground"
            >
              <span className="truncate">{t("settings.automations.value.addDate")}</span>
            </Button>
          }
        />
        <EmptyToggleButton pressed={hasEmpty} onToggle={() => toggle("none")} />
      </div>
      <ValueChips
        values={values}
        renderLabel={(item) =>
          item === "none" ? emptyLabel : isoDayPattern.test(item) ? formatDay(item) : item
        }
        labelText={(item) =>
          item === "none" ? emptyLabel : isoDayPattern.test(item) ? formatDay(item) : item
        }
        onRemove={toggle}
      />
    </Field>
  );
}

function NumberMultiField({
  id: idProp,
  label,
  values,
  draft,
  error,
  onDraftChange,
  onError,
  onChange,
}: {
  id?: string;
  label: string;
  values: string[];
  draft: string;
  error?: string;
  onDraftChange: (next: string) => void;
  onError: (error: string | null) => void;
  onChange: (next: string[]) => void;
}) {
  const generatedId = useId();
  const id = idProp ?? generatedId;
  const addButtonRef = useRef<HTMLButtonElement>(null);
  const emptyButtonRef = useRef<HTMLButtonElement>(null);
  const hasEmpty = values.includes("none");
  const emptyLabel = t("settings.automations.value.empty");

  const toggle = (item: string) => {
    onChange(
      values.includes(item) ? values.filter((existing) => existing !== item) : [...values, item],
    );
  };

  const commitDraft = () => {
    const trimmed = draft.trim();
    if (!trimmed) {
      if (error) onError(null);
      return;
    }
    const parsed = parsePlainDecimal(trimmed);
    if (!parsed.ok) {
      onError(decimalErrorText(parsed.reason));
      return;
    }
    if (!values.includes(parsed.value) && values.length >= maxRuleValues) {
      onError(t("settings.automations.error.valuesLimit"));
      return;
    }
    onError(null);
    onDraftChange("");
    if (!values.includes(parsed.value)) onChange([...values, parsed.value]);
  };

  const toggleEmpty = () => {
    const next = values.includes("none")
      ? values.filter((existing) => existing !== "none")
      : [...values, "none"];
    const trimmed = draft.trim();
    if (!trimmed) {
      onChange(next);
      return;
    }
    const parsed = parsePlainDecimal(trimmed);
    if (!parsed.ok) {
      onError(decimalErrorText(parsed.reason));
      onChange(next);
      return;
    }
    const withPending = next.includes(parsed.value) ? next : [...next, parsed.value];
    if (withPending.length > maxRuleValues) {
      onError(t("settings.automations.error.valuesLimit"));
      onChange(next);
      return;
    }
    onError(null);
    onDraftChange("");
    onChange(withPending);
  };

  return (
    <Field data-invalid={Boolean(error)}>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <div className="flex min-w-0 items-center gap-2 text-foreground">
        <Input
          id={id}
          type="text"
          inputMode="decimal"
          autoComplete="off"
          placeholder={t("settings.automations.value.numberPlaceholder")}
          aria-invalid={Boolean(error)}
          aria-describedby={error ? `${id}-error` : undefined}
          className="min-w-0 flex-1 tabular-nums"
          value={draft}
          onChange={(e) => {
            onDraftChange(e.target.value);
          }}
          onBlur={(e) => {
            if (
              e.relatedTarget === addButtonRef.current ||
              e.relatedTarget === emptyButtonRef.current
            ) {
              return;
            }
            commitDraft();
          }}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              e.preventDefault();
              commitDraft();
            }
          }}
        />
        <Button
          ref={addButtonRef}
          type="button"
          variant="outline"
          onClick={commitDraft}
          className="shrink-0"
        >
          {t("settings.automations.value.addNumber")}
        </Button>
        <EmptyToggleButton buttonRef={emptyButtonRef} pressed={hasEmpty} onToggle={toggleEmpty} />
      </div>
      {error && <FieldError id={`${id}-error`}>{error}</FieldError>}
      <ValueChips
        values={values}
        renderLabel={(item) =>
          item === "none"
            ? emptyLabel
            : Number.isFinite(Number(item))
              ? formatNumber(Number(item))
              : item
        }
        labelText={(item) =>
          item === "none"
            ? emptyLabel
            : Number.isFinite(Number(item))
              ? formatNumber(Number(item))
              : item
        }
        onRemove={toggle}
      />
    </Field>
  );
}

/** Values that no list offers, with commas between them and an explicit Empty toggle. */
function ValuesField({
  label,
  values,
  onChange,
}: {
  label: string;
  values: string[];
  onChange: (next: string[]) => void;
}) {
  const id = useId();
  const hasEmpty = values.includes("none");
  const [text, setText] = useState(() =>
    values
      .filter((value) => value !== "none")
      .map((value) => value.replaceAll(",", "\\,"))
      .join(", "),
  );
  const update = (nextText: string, includeEmpty: boolean) => {
    const parsed = parseList(nextText).filter((item) => item !== "none");
    onChange(includeEmpty ? ["none", ...parsed] : parsed);
  };
  return (
    <Field>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <div className="flex min-w-0 items-center gap-2">
        <Input
          id={id}
          className="min-w-0 flex-1"
          value={text}
          onChange={(e) => {
            setText(e.target.value);
            update(e.target.value, hasEmpty);
          }}
        />
        <EmptyToggleButton pressed={hasEmpty} onToggle={() => update(text, !hasEmpty)} />
      </div>
      <FieldDescription>{t("settings.automations.valuesHint")}</FieldDescription>
    </Field>
  );
}

function TriggerSingleValueText({
  raw,
  field,
  customField,
  lookup,
  workspaceId,
  knownIssues,
}: {
  raw: string;
  field: string | undefined;
  customField: CustomField | undefined;
  lookup: AutomationLookup;
  workspaceId: string;
  knownIssues: Record<string, IssueChoice>;
}) {
  if (raw === "none") {
    return (
      <span>
        {field === "priority" ? t("common.priority.none") : t("settings.automations.value.empty")}
      </span>
    );
  }
  if (field === "parent_id") {
    return <IssueRefText workspaceId={workspaceId} issueRef={raw} knownIssues={knownIssues} />;
  }
  if (field === "start_date" || field === "due_date" || customField?.type === "date") {
    return <span>{isoDayPattern.test(raw) ? formatDay(raw) : raw}</span>;
  }
  if (field === "estimate" || customField?.type === "number") {
    return <span>{Number.isFinite(Number(raw)) ? formatNumber(Number(raw)) : raw}</span>;
  }
  if (customField?.type === "checkbox") {
    return (
      <span>
        {raw === "true"
          ? t("issues.filter.checked")
          : raw === "false"
            ? t("issues.filter.unchecked")
            : raw}
      </span>
    );
  }
  if (customField?.type === "user") {
    return <span>{summarizeValue("assignee_id", raw, lookup)}</span>;
  }
  return <span>{field ? summarizeValue(field, raw, lookup) : raw}</span>;
}

function StoredConditionValue({
  condKey,
  raw,
  fields,
  lookup,
  workspaceId,
  knownIssues,
}: {
  condKey: string;
  raw: string;
  fields: readonly CustomField[];
  lookup: AutomationLookup;
  workspaceId: string;
  knownIssues: Record<string, IssueChoice>;
}) {
  if (condKey === "q") {
    return (
      <span className="inline-flex flex-wrap items-center gap-1">
        <span className="text-muted-foreground">: </span>
        <span>{raw}</span>
      </span>
    );
  }
  const meta = describeStoredConditionKey(condKey, fields);
  const { values, negated } = splitNegation(parseList(raw));
  const emptyText = t("settings.automations.value.empty");

  const renderItem = (item: string) => {
    if (meta.prefix === "field_empty") {
      return (
        <span>
          {item === "true"
            ? t("issues.filter.noValue")
            : item === "false"
              ? t("issues.filter.anyValue")
              : item}
        </span>
      );
    }
    if (meta.prefix === "field_from" || meta.prefix === "field_to") {
      if (meta.customField?.type === "date" && isoDayPattern.test(item)) {
        return <span>{formatDay(item)}</span>;
      }
      if (meta.customField?.type === "number" && Number.isFinite(Number(item))) {
        return <span>{formatNumber(Number(item))}</span>;
      }
      return <span>{item}</span>;
    }
    if (meta.prefix === "field") {
      if (item === "none") return <span>{emptyText}</span>;
      if (meta.customField?.type === "user") {
        return <span>{summarizeValue("assignee_id", item, lookup)}</span>;
      }
      if (meta.customField?.type === "checkbox") {
        return (
          <span>
            {item === "true"
              ? t("issues.filter.checked")
              : item === "false"
                ? t("issues.filter.unchecked")
                : item}
          </span>
        );
      }
      if (meta.customField?.type === "date" && isoDayPattern.test(item)) {
        return <span>{formatDay(item)}</span>;
      }
      if (meta.customField?.type === "number" && Number.isFinite(Number(item))) {
        return <span>{formatNumber(Number(item))}</span>;
      }
      return <span>{item}</span>;
    }
    switch (condKey) {
      case "sprint_id":
        if (item === "none") return <span>{t("issues.none.sprint")}</span>;
        if (item === "active") return <span>{t("issues.filter.activeSprint")}</span>;
        return <span>{summarizeValue("sprint_id", item, lookup)}</span>;
      case "release_id":
        if (item === "none") return <span>{t("issues.none.release")}</span>;
        return <span>{summarizeValue("release_ids", item, lookup)}</span>;
      case "reporter_id":
        return <span>{summarizeValue("assignee_id", item, lookup)}</span>;
      case "parent_id":
        if (item === "none") return <span>{emptyText}</span>;
        return <IssueRefText workspaceId={workspaceId} issueRef={item} knownIssues={knownIssues} />;
      case "due_date":
      case "start_date":
        return (
          <span>
            {item === "none"
              ? t("issues.filter.noValue")
              : item === "any"
                ? t("issues.filter.anyValue")
                : item}
          </span>
        );
      case "due_from":
      case "due_to":
      case "start_from":
      case "start_to":
      case "created_from":
      case "created_to":
      case "finished_from":
      case "finished_to":
        return <span>{isoDayPattern.test(item) ? formatDay(item) : item}</span>;
      case "ready":
        return <span>{item === "true" ? t("issues.filter.ready") : item}</span>;
      case "blocked":
        return (
          <span>
            {item === "true"
              ? t("issues.filter.blocked")
              : item === "false"
                ? t("issues.filter.notBlocked")
                : item}
          </span>
        );
      case "standard":
        return (
          <span>
            {item === "complete"
              ? t("issues.filter.complete")
              : item === "incomplete"
                ? t("issues.filter.incomplete")
                : item}
          </span>
        );
      case "agent_state":
        if (item === "none") return <span>{t("issues.filter.noAgent")}</span>;
        if (item === "waiting") return <span>{t("issues.agent.waitingAny")}</span>;
        if (agentStateSet.has(item)) {
          return <span>{t(`issues.agent.${item}` as "issues.agent.queued")}</span>;
        }
        return <span>{item}</span>;
      default:
        return <span>{item}</span>;
    }
  };

  const uniqueValues = [...new Set(values)];
  if (uniqueValues.length === 0) return <span> {raw}</span>;
  return (
    <span className="inline-flex flex-wrap items-center gap-1">
      {negated ? (
        <Badge
          variant="outline"
          className="ml-1 border-[var(--tag-amber)]/60 bg-[var(--tag-amber)]/10 text-foreground"
        >
          {t("settings.automations.condition.not")}
        </Badge>
      ) : (
        <span className="text-muted-foreground">: </span>
      )}
      {uniqueValues.map((item, idx) => (
        <span key={item} className="inline-flex items-center">
          {idx > 0 && <span className="mr-1 text-muted-foreground">,</span>}
          {renderItem(item)}
        </span>
      ))}
    </span>
  );
}

function MultiValueField({
  label,
  options,
  values,
  onChange,
  emptyLabel = t("settings.automations.condition.any"),
  triggerId,
  triggerLabel,
  hideLabel = false,
  className,
}: {
  label: string;
  options: PickerOption[];
  values: string[];
  onChange: (next: string[]) => void;
  emptyLabel?: string;
  triggerId?: string;
  triggerLabel?: string;
  hideLabel?: boolean;
  className?: string;
}) {
  const generatedId = useId();
  const id = triggerId ?? generatedId;
  const [open, setOpen] = useState(false);
  const display =
    values.length === 0
      ? emptyLabel
      : values.map((v) => options.find((o) => o.value === v)?.label ?? v).join(", ");

  const toggle = (value: string) => {
    const exists = values.includes(value);
    onChange(exists ? values.filter((item) => item !== value) : [...values, value]);
  };

  const button = (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button
          id={id}
          type="button"
          variant="outline"
          aria-label={triggerLabel ?? `${label}: ${display}`}
          className={cn(
            "w-full justify-between font-normal",
            values.length === 0 && "text-muted-foreground",
            className,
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
  );

  if (hideLabel) return button;
  return (
    <Field>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      {button}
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
  const triggerId = useId();
  const display =
    values.length === 0
      ? t("settings.automations.condition.any")
      : values.map((v) => options.find((o) => o.value === v)?.label ?? v).join(", ");
  const opText =
    values.length === 0
      ? ""
      : t(negated ? "issues.filter.isNot" : "issues.filter.is", { name: label });
  const triggerLabel =
    values.length === 0
      ? `${label}: ${display}`
      : `${opText.endsWith(":") ? opText : `${opText}:`} ${display}`;

  return (
    <Field>
      <FieldLabel htmlFor={triggerId}>{label}</FieldLabel>
      <div className="flex min-w-0 items-center gap-2">
        <MultiValueField
          label={label}
          options={options}
          values={values}
          triggerId={triggerId}
          triggerLabel={triggerLabel}
          hideLabel
          className="min-w-0 flex-1"
          onChange={(nextValues) => onChange(nextValues, nextValues.length > 0 ? negated : false)}
        />
        {values.length > 0 && (
          <Choice
            label={t("settings.automations.condition.operator", { field: label })}
            value={negated ? "not" : "is"}
            options={[
              { value: "is", label: t("settings.automations.condition.is") },
              { value: "not", label: t("settings.automations.condition.not") },
            ]}
            onChange={(op) => onChange(values, op === "not")}
            className={cn(
              "w-auto shrink-0",
              negated &&
                "border-[var(--tag-amber)]/60 bg-[var(--tag-amber)]/10 font-medium text-foreground",
            )}
          />
        )}
      </div>
    </Field>
  );
}
