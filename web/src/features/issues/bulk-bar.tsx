import { Archive, Trash2, X } from "lucide-react";
import { useState } from "react";
import { useBulkIssues } from "@/api/issues";
import type { BulkIssues, Issue } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { DatePicker } from "@/components/date-picker";
import { IconButton } from "@/components/icon-button";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { ChangePicker, type IssueChange } from "./actions/change-picker";
import { type ChangeAction, sharedProject } from "./actions/list";
import { reportFailed } from "./bulk-result";
import type { Lookup } from "./lookup";
import type { Selection } from "./selection";

/** Changes every selected issue at once. Shown while anything is selected. */
export function BulkBar({ selection, lookup }: { selection: Selection; lookup: Lookup }) {
  const bulk = useBulkIssues();
  const [deleting, setDeleting] = useState(false);
  const [dating, setDating] = useState(false);
  const issues = selection.issues.filter(lookup.canWrite);
  if (selection.issues.length === 0) return null;

  const ids = issues.map((issue) => issue.id);
  const count = selection.issues.length;
  const shared = sharedProject(issues, lookup.project);

  const run = async (input: BulkIssues) => {
    reportFailed(await bulk.mutateAsync(input));
  };
  const change = (input: IssueChange) => {
    // A failure is shown as a toast by the query client.
    void run({ ids, change: input }).catch(() => {});
  };

  const picker = (action: ChangeAction, label: string) => (
    <ChangePicker
      action={action}
      issues={issues}
      project={shared}
      workspaceId={lookup.workspaceId}
      onChange={change}
      trigger={<Button variant="ghost">{label}</Button>}
    />
  );

  return (
    <section
      aria-label={t("issues.bulk.label")}
      // With little room the changes stand in a line of their own that scrolls.
      className="absolute inset-x-(--gutter) bottom-4 z-30 mx-auto flex w-fit max-w-[calc(100%-2*var(--gutter))] flex-wrap items-center gap-1 rounded-lg border bg-popover p-1.5 shadow-lg"
    >
      <p role="status" className="px-2.75 font-medium tabular-nums">
        {t("issues.bulk.selected", { count })}
      </p>
      {issues.length > 0 && (
        <>
          <div className="no-scrollbar flex gap-1 @max-3xl:order-last @max-3xl:w-full @max-3xl:overflow-x-auto">
            {shared && picker("status", t("issues.field.status"))}
            {picker("priority", t("issues.field.priority"))}
            {picker("assignee", t("issues.field.assignee"))}
            {picker("labels", t("issues.field.labels"))}
            <Button variant="ghost" onClick={() => setDating(true)}>
              {t("issues.field.due")}
            </Button>
            {shared?.sprints_enabled && picker("sprint", t("issues.field.sprint"))}
          </div>
          <IconButton
            size="icon"
            className="@max-3xl:ml-auto"
            label={t("issues.action.archive")}
            disabled={bulk.isPending}
            onClick={() => void run({ ids, action: "archive" }).catch(() => {})}
          >
            <Archive aria-hidden="true" />
          </IconButton>
          <span aria-hidden="true" className="mx-1 h-4 w-px bg-border" />
          <IconButton
            size="icon"
            label={t("issues.action.trash")}
            onClick={() => setDeleting(true)}
          >
            <Trash2 aria-hidden="true" />
          </IconButton>
        </>
      )}
      <IconButton
        size="icon"
        label={t("issues.bulk.clear")}
        shortcut="close"
        onClick={selection.clear}
      >
        <X aria-hidden="true" />
      </IconButton>
      <ConfirmDialog
        open={deleting}
        onOpenChange={setDeleting}
        title={t("issues.bulk.trashTitle", { count: ids.length })}
        description={t("issues.trash.description")}
        confirmLabel={t("issues.action.trash")}
        onConfirm={() => run({ ids, action: "delete" })}
      />
      <DueDateDialog
        issues={issues}
        open={dating}
        onOpenChange={setDating}
        onConfirm={(due_date) => run({ ids, change: { due_date } })}
      />
    </section>
  );
}

/** One due date for all, or none. Starts with the one they share. */
function DueDateDialog({
  issues,
  open,
  onOpenChange,
  onConfirm,
}: {
  issues: Issue[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** "" takes the dates away. */
  onConfirm: (day: string) => Promise<void>;
}) {
  const [chosen, setChosen] = useState<string | null>();
  const days = new Set(issues.map((issue) => issue.due_date));
  const [first = null] = days;
  const day = chosen === undefined ? (days.size === 1 ? first : null) : chosen;
  const dated = issues.filter((issue) => issue.due_date !== null).length;
  const count = day ? issues.length : dated;
  /** Someone chose to have no date. Until then nothing is chosen. */
  const removing = chosen === null && dated > 0;

  return (
    <ConfirmDialog
      open={open}
      onOpenChange={(next) => {
        onOpenChange(next);
        setChosen(undefined);
      }}
      destructive={false}
      title={t("issues.bulk.dueTitle", { count: issues.length })}
      description={
        day
          ? t("issues.bulk.dueSet", { count, date: formatDay(day) })
          : removing
            ? t("issues.bulk.dueClear", { count })
            : t("issues.bulk.dueChoose")
      }
      confirmLabel={t(removing ? "issues.bulk.dueRemove" : "issues.bulk.dueSubmit")}
      disabled={!day && !removing}
      onConfirm={() => onConfirm(day ?? "")}
    >
      <DatePicker label={t("issues.field.due")} value={day} onChange={setChosen} />
    </ConfirmDialog>
  );
}
