import { AlertTriangle } from "lucide-react";
import type { ReactNode } from "react";
import type { Automation, AutomationAction, AutomationInput } from "@/api/types";
import { FormError } from "@/components/error-state";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { DialogBody, DialogFooter } from "@/components/ui/dialog";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { Modal } from "../components/form";
import { type AutomationLookup, summarizeAction, summarizeTrigger } from "./summary";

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

function actionDetails(action: AutomationAction, lookup: AutomationLookup): string {
  const head = summarizeAction(action, lookup);
  switch (action.do) {
    case "comment":
    case "notify":
      return action.text ? `${head}\n${action.text}` : head;
    case "create_issue":
      return action.description ? `${head}\n${action.description}` : head;
    case "start_agent":
      return action.text ? `${head}\n${action.text}` : head;
    default:
      return head;
  }
}

function conditionLines(condition: Record<string, string> | undefined): string {
  const entries = Object.entries(condition ?? {}).filter(([, value]) => value !== "");
  if (entries.length === 0) return t("settings.automations.conditionNone");
  return entries
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([key, value]) => `${key}: ${value}`)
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
  const draftCond = conditionLines(draft.condition);
  const latestCond = conditionLines(latest.condition);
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
      draft: String(draft.max_per_hour ?? 60),
      latest: String(latest.max_per_hour),
    },
  ];
}

export function ConflictCompareDialog({
  open,
  onOpenChange,
  draft,
  latest,
  lookup,
  onKeep,
  onDiscard,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  draft: AutomationInput;
  latest: Automation | null;
  lookup: AutomationLookup;
  onKeep: () => void;
  onDiscard: () => void;
}) {
  const rows = latest ? compareRows(draft, latest, lookup) : [];

  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title={t("settings.automations.conflictCompare")}
      className="sm:max-w-3xl"
    >
      <DialogBody>
        <div className="grid gap-3">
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
      </DialogBody>
      <DialogFooter className="flex-wrap">
        <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
          {t("common.close")}
        </Button>
        <Button type="button" variant="outline" onClick={onKeep}>
          {t("settings.automations.conflictKeep")}
        </Button>
        <Button type="button" variant="destructive" onClick={onDiscard}>
          {t("settings.automations.reload")}
        </Button>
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
