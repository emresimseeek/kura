import { Archive, Trash2, X } from "lucide-react";
import { useState } from "react";
import { useBulkIssues } from "@/api/issues";
import type { BulkIssues, Issue } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { IconButton } from "@/components/icon-button";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { ChangePicker, type IssueChange } from "./actions/change-picker";
import { type ChangeAction, sharedProject } from "./actions/list";
import { reportFailed, useTrashIssues } from "./bulk-result";
import type { Lookup } from "./lookup";
import type { Selection } from "./selection";
import { type When, whenOf } from "./when";
import { WhenField } from "./when-field";

/** Changes every selected issue at once. Shown while anything is selected. */
export function BulkBar({
  selection,
  lookup,
  className,
}: {
  selection: Selection;
  lookup: Lookup;
  className?: string;
}) {
  const bulk = useBulkIssues();
  const trash = useTrashIssues();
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
      data-bulk-bar=""
      // With little room the changes stand in a line of their own that scrolls.
      className={cn(
        "absolute inset-x-(--gutter) bottom-4 z-30 mx-auto flex w-fit max-w-[calc(100%-2*var(--gutter))] flex-wrap items-center gap-1 rounded-lg border bg-popover p-1.5 shadow-lg",
        className,
      )}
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
              {t("issues.when.dates")}
            </Button>
            {shared?.sprints_enabled && picker("sprint", t("issues.field.sprint"))}
          </div>
          <IconButton
            size="icon"
            className="@max-3xl:ml-auto"
            label={t("issues.action.archive")}
            pending={
              bulk.isPending && "action" in bulk.variables && bulk.variables.action === "archive"
            }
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
        onConfirm={() => trash(ids)}
      />
      <DatesDialog
        issues={issues}
        open={dating}
        onOpenChange={setDating}
        onConfirm={(change) => run({ ids, change })}
      />
    </section>
  );
}

/** The same dates for all. Starts with those they share, and sends only what was chosen here. */
function DatesDialog({
  issues,
  open,
  onOpenChange,
  onConfirm,
}: {
  issues: Issue[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onConfirm: (change: IssueChange) => Promise<void>;
}) {
  const [chosen, setChosen] = useState<Partial<When>>({});
  const all = issues.map(whenOf);
  const shared = (name: keyof When) => {
    const days = new Set(all.map((when) => when[name]));
    return days.size === 1 ? (all[0]?.[name] ?? null) : null;
  };
  const value = { start: shared("start"), due: shared("due"), ...chosen };
  const count = issues.length;
  const dated = (name: keyof When) => all.filter((when) => when[name] !== null).length;
  const change: IssueChange = {};
  const says: string[] = [];
  if (chosen.start) {
    change.start_date = chosen.start;
    says.push(t("issues.bulk.startSet", { count, date: formatDay(chosen.start) }));
  } else if (chosen.start === null && dated("start") > 0) {
    change.start_date = "";
    says.push(t("issues.bulk.startClear", { count: dated("start") }));
  }
  if (chosen.due) {
    change.due_date = chosen.due;
    says.push(t("issues.bulk.dueSet", { count, date: formatDay(chosen.due) }));
  } else if (chosen.due === null && dated("due") > 0) {
    change.due_date = "";
    says.push(t("issues.bulk.dueClear", { count: dated("due") }));
  }

  return (
    <ConfirmDialog
      open={open}
      onOpenChange={(next) => {
        onOpenChange(next);
        setChosen({});
      }}
      destructive={false}
      title={t("issues.bulk.datesTitle", { count })}
      // As high with one line as with two, so that the fields stay in their place.
      description={
        <div className="min-h-10">
          {says.length > 0
            ? says.map((line) => <p key={line}>{line}</p>)
            : t("issues.bulk.datesChoose")}
        </div>
      }
      confirmLabel={t("issues.bulk.datesSubmit")}
      disabled={says.length === 0}
      onConfirm={() => onConfirm(change)}
    >
      <WhenField
        value={value}
        onChange={(_, changed) => setChosen((before) => ({ ...before, ...changed }))}
      />
    </ConfirmDialog>
  );
}
