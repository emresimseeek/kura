import { AlertTriangle } from "lucide-react";
import type { ReactNode } from "react";
import type { Automation, AutomationAction, AutomationInput } from "@/api/types";
import { ErrorState, FormError } from "@/components/error-state";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { DialogBody, DialogFooter } from "@/components/ui/dialog";
import { SpinnerIcon } from "@/components/ui/spinner";
import { splitNegation } from "@/features/issues/filter-values";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { Modal } from "../components/form";
import {
  type AutomationLookup,
  summarizeAction,
  summarizeTrigger,
  summarizeValue,
} from "./summary";

export interface ConflictState {
  latest: Automation | null;
  loading: boolean;
  error: unknown;
  deleted: boolean;
  comparing: boolean;
}

export function ConflictBanner({
  conflict,
  onKeep,
  onCompare,
  onDiscard,
}: {
  conflict: ConflictState;
  onKeep: () => void;
  onCompare: () => void;
  onDiscard: () => void;
}) {
  return (
    <Alert className="border-[var(--tag-amber)]/50">
      <AlertTriangle aria-hidden="true" className="text-[var(--tag-amber)]" />
      <AlertDescription className="grid gap-2">
        <span>
          {conflict.deleted
            ? t("settings.automations.conflictDeleted")
            : t("settings.automations.conflict")}
        </span>
        {conflict.error != null && !conflict.deleted && <FormError error={conflict.error} />}
        {!conflict.deleted && (
          <div className="flex flex-wrap gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              pending={conflict.loading}
              onClick={onKeep}
            >
              {t("settings.automations.conflictKeep")}
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              pending={conflict.loading}
              onClick={onCompare}
            >
              {t("settings.automations.conflictCompare")}
            </Button>
            <Button type="button" variant="outline" size="sm" onClick={onDiscard}>
              {t("settings.automations.reload")}
            </Button>
          </div>
        )}
      </AlertDescription>
    </Alert>
  );
}

function parseCommaList(raw: string): string[] {
  return raw
    .split(/(?<!\\),/)
    .map((item) => item.replaceAll("\\,", ",").trim())
    .filter(Boolean);
}

function conditionLabel(key: string): string {
  switch (key) {
    case "status_id":
      return t("settings.automations.condition.status_id");
    case "category":
      return t("settings.automations.condition.category");
    case "type_id":
      return t("settings.automations.condition.type_id");
    case "priority":
      return t("settings.automations.condition.priority");
    case "label_id":
      return t("settings.automations.condition.label_id");
    case "assignee_id":
      return t("settings.automations.condition.assignee_id");
    default:
      return key;
  }
}

function actionDetails(action: AutomationAction, lookup: AutomationLookup): string {
  const head = summarizeAction(action, lookup);
  switch (action.do) {
    case "comment":
    case "notify":
    case "start_agent":
      return action.text ? `${head}\n${action.text}` : head;
    case "create_issue": {
      const lines = [head];
      if (action.status_id) {
        lines.push(
          `${t("settings.automations.field.status_id")}: ${summarizeValue("status_id", action.status_id, lookup)}`,
        );
      }
      if (action.type_id) {
        lines.push(
          `${t("settings.automations.field.type_id")}: ${summarizeValue("type_id", action.type_id, lookup)}`,
        );
      }
      if (action.priority) {
        lines.push(
          `${t("settings.automations.field.priority")}: ${summarizeValue("priority", action.priority, lookup)}`,
        );
      }
      if (action.assignee_id) {
        lines.push(
          `${t("settings.automations.field.assignee_id")}: ${summarizeValue("assignee_id", action.assignee_id, lookup)}`,
        );
      }
      if (action.sprint_id) {
        lines.push(
          `${t("settings.automations.field.sprint_id")}: ${summarizeValue("sprint_id", action.sprint_id, lookup)}`,
        );
      }
      if (action.add_label_ids && action.add_label_ids.length > 0) {
        lines.push(
          `${t("settings.automations.set.addLabels")}: ${action.add_label_ids
            .map((id) => summarizeValue("label_id", id, lookup))
            .join(", ")}`,
        );
      }
      if (action.due_in_days !== undefined) {
        lines.push(`${t("settings.automations.set.dueInDays")}: ${action.due_in_days}`);
      }
      if (action.description) {
        lines.push(action.description);
      }
      return lines.join("\n");
    }
    default:
      return head;
  }
}

function conditionLines(
  condition: Record<string, string> | undefined,
  lookup: AutomationLookup,
): string {
  const entries = Object.entries(condition ?? {}).filter(([, value]) => value !== "");
  if (entries.length === 0) return t("settings.automations.conditionNone");
  return entries
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([key, raw]) => {
      const label = conditionLabel(key);
      const { values, negated } = splitNegation(parseCommaList(raw));
      if (values.length === 0) return `${label}: ${raw}`;
      const formatted = values.map((v) => summarizeValue(key, v, lookup)).join(", ");
      return negated
        ? `${label}: ${t("settings.automations.condition.not")}: ${formatted}`
        : `${label}: ${formatted}`;
    })
    .join("\n");
}

function onOff(value: boolean | undefined): string {
  return value ? t("settings.automations.on") : t("settings.automations.off");
}

interface CompareRow {
  key: string;
  label: string;
  draft: string;
  latest: string;
}

function compareRows(
  draft: AutomationInput,
  latest: Automation,
  lookup: AutomationLookup,
  draftMaxPerHour?: string,
): CompareRow[] {
  const draftTrigger = draft.trigger
    ? [
        summarizeTrigger(draft.trigger, lookup),
        draft.trigger.on === "schedule" && draft.trigger.date ? draft.trigger.date : "",
      ]
        .filter(Boolean)
        .join(" · ")
    : "—";
  const latestTrigger = [
    summarizeTrigger(latest.trigger, lookup),
    latest.trigger.on === "schedule" && latest.trigger.date ? latest.trigger.date : "",
  ]
    .filter(Boolean)
    .join(" · ");
  const draftCond = conditionLines(draft.condition, lookup);
  const latestCond = conditionLines(latest.condition, lookup);
  const draftActions =
    (draft.actions ?? []).map((act, i) => `${i + 1}. ${actionDetails(act, lookup)}`).join("\n\n") ||
    "—";
  const latestActions =
    latest.actions.map((act, i) => `${i + 1}. ${actionDetails(act, lookup)}`).join("\n\n") || "—";

  return [
    {
      key: "name",
      label: t("settings.automations.name"),
      draft: draft.name ?? "",
      latest: latest.name,
    },
    {
      key: "enabled",
      label: t("settings.automations.enabled"),
      draft: onOff(draft.enabled),
      latest: onOff(latest.enabled),
    },
    {
      key: "trigger",
      label: t("settings.automations.trigger"),
      draft: draftTrigger,
      latest: latestTrigger,
    },
    {
      key: "condition",
      label: t("settings.automations.condition"),
      draft: draftCond,
      latest: latestCond,
    },
    {
      key: "actions",
      label: t("settings.automations.actions"),
      draft: draftActions,
      latest: latestActions,
    },
    {
      key: "afterRules",
      label: t("settings.automations.afterRules"),
      draft: onOff(draft.after_rules),
      latest: onOff(latest.after_rules),
    },
    {
      key: "maxPerHour",
      label: t("settings.automations.maxPerHour"),
      draft:
        draftMaxPerHour !== undefined
          ? draftMaxPerHour
          : draft.max_per_hour === undefined
            ? ""
            : String(draft.max_per_hour),
      latest: String(latest.max_per_hour),
    },
  ];
}

export function ConflictCompareDialog({
  open,
  onOpenChange,
  draft,
  draftMaxPerHour,
  latest,
  loading = false,
  error = null,
  deleted = false,
  lookup,
  onRetry,
  onKeep,
  onDiscard,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  draft: AutomationInput;
  draftMaxPerHour?: string;
  latest: Automation | null;
  loading?: boolean;
  error?: unknown;
  deleted?: boolean;
  lookup: AutomationLookup;
  onRetry?: () => void;
  onKeep: () => void;
  onDiscard: () => void;
}) {
  const rows = latest ? compareRows(draft, latest, lookup, draftMaxPerHour) : [];

  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title={t("settings.automations.conflictCompare")}
      className="sm:max-w-3xl"
    >
      <DialogBody>
        {deleted ? (
          <Alert className="border-[var(--tag-amber)]/50">
            <AlertTriangle aria-hidden="true" className="text-[var(--tag-amber)]" />
            <AlertDescription>{t("settings.automations.conflictDeleted")}</AlertDescription>
          </Alert>
        ) : latest ? (
          <div className="grid gap-3">
            {error != null && <FormError error={error} />}
            {rows.map((row) => {
              const changed = row.draft !== row.latest;
              return (
                <div
                  key={row.key}
                  className={cn(
                    "grid gap-2 rounded-lg border p-3",
                    changed && "border-[var(--tag-amber)]/50 bg-[var(--tag-amber)]/5",
                  )}
                >
                  <div className="flex items-center gap-2">
                    <span className="font-medium text-xs">{row.label}</span>
                    {changed && (
                      <Badge variant="secondary">{t("settings.automations.changed")}</Badge>
                    )}
                  </div>
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <CompareSide label={t("settings.automations.conflictDraft")}>
                      {row.draft}
                    </CompareSide>
                    <CompareSide label={t("settings.automations.conflictLatest")}>
                      {row.latest}
                    </CompareSide>
                  </div>
                </div>
              );
            })}
          </div>
        ) : loading ? (
          <div
            role="status"
            className="flex items-center justify-center gap-2 py-8 text-muted-foreground text-sm"
          >
            <SpinnerIcon />
            <span>{t("common.loading")}</span>
          </div>
        ) : error != null ? (
          <ErrorState error={error} onRetry={onRetry} className="py-6" />
        ) : null}
      </DialogBody>
      <DialogFooter className="flex-wrap">
        <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
          {t("common.close")}
        </Button>
        {!deleted && (
          <>
            <Button
              type="button"
              variant="outline"
              pending={loading}
              disabled={!latest}
              onClick={onKeep}
            >
              {t("settings.automations.conflictKeep")}
            </Button>
            <Button
              type="button"
              variant="destructive"
              disabled={!latest || loading}
              onClick={onDiscard}
            >
              {t("settings.automations.reload")}
            </Button>
          </>
        )}
      </DialogFooter>
    </Modal>
  );
}

function CompareSide({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid min-w-0 content-start gap-1">
      <span className="text-muted-foreground text-xs">{label}</span>
      <p className="whitespace-pre-wrap break-words rounded-md border bg-background px-2.5 py-1.5 text-sm">
        {children}
      </p>
    </div>
  );
}
