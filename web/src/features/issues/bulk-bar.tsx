import { Archive, Trash2, X } from "lucide-react";
import { useState } from "react";
import { toast } from "sonner";
import { useBulkIssues } from "@/api/issues";
import type { BulkIssues, Priority } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { IconButton } from "@/components/icon-button";
import { Button } from "@/components/ui/button";
import { UserPicker } from "@/components/user-picker";
import { commonLabelIds, labelChange } from "@/features/issue-extras";
import { t } from "@/i18n";
import { codeMessage } from "@/lib/errors";
import { canChangeStatus, type Lookup } from "./lookup";
import { OptionPicker } from "./picker";
import { LabelPicker, priorityOptions, SprintPicker, statusOptions } from "./property-pickers";
import type { Selection } from "./selection";

/** Changes every selected issue at once. Shown while anything is selected. */
export function BulkBar({ selection, lookup }: { selection: Selection; lookup: Lookup }) {
  const bulk = useBulkIssues();
  const [deleting, setDeleting] = useState(false);
  const issues = selection.issues.filter(lookup.canWrite);
  const [first] = issues;
  if (selection.issues.length === 0) return null;

  const ids = issues.map((issue) => issue.id);
  const count = selection.issues.length;
  const project = first && lookup.project(first);
  // Statuses and sprints belong to one project.
  const shared = issues.every((issue) => issue.project_id === first?.project_id)
    ? project
    : undefined;

  const run = async (input: BulkIssues) => {
    const { failed } = await bulk.mutateAsync(input);
    const [example] = failed;
    if (example) {
      const detail = codeMessage(example.code, example.detail);
      toast.error(t("issues.bulk.failed", { count: failed.length, detail }));
    }
  };
  const change = (input: Extract<BulkIssues, { change: unknown }>["change"]) => {
    // A failure is shown as a toast by the query client.
    void run({ ids, change: input }).catch(() => {});
  };

  const common = commonLabelIds(issues);
  // Issues keep their other labels.
  const changeLabels = (next: string[]) => change(labelChange(common, next));

  return (
    <section
      aria-label={t("issues.bulk.label")}
      className="fixed inset-x-2 bottom-4 z-30 mx-auto flex w-fit max-w-full flex-wrap items-center gap-1 rounded-lg border bg-popover p-1.5 shadow-lg"
    >
      <p role="status" className="px-2 font-medium tabular-nums">
        {t("issues.bulk.selected", { count })}
      </p>
      {issues.length > 0 && (
        <>
          {shared && (
            <OptionPicker
              label={t("issues.field.status")}
              options={statusOptions(shared).filter((option) =>
                issues.every((issue) => canChangeStatus(shared, issue.status_id, option.value)),
              )}
              value={[]}
              onChange={([status]) => change({ status_id: status })}
              trigger={<Button variant="ghost">{t("issues.field.status")}</Button>}
            />
          )}
          <OptionPicker
            label={t("issues.field.priority")}
            options={priorityOptions()}
            value={[]}
            onChange={([priority]) => change({ priority: priority as Priority })}
            trigger={<Button variant="ghost">{t("issues.field.priority")}</Button>}
          />
          <UserPicker
            workspaceId={lookup.workspaceId}
            value={null}
            onChange={(id) => change({ assignee_id: id ?? "" })}
            label={t("issues.field.assignee")}
            trigger={<Button variant="ghost">{t("issues.field.assignee")}</Button>}
          />
          <LabelPicker
            value={common}
            onChange={changeLabels}
            trigger={<Button variant="ghost">{t("issues.field.labels")}</Button>}
          />
          {shared?.sprints_enabled && (
            <SprintPicker
              projectId={shared.id}
              value={undefined}
              onChange={(id) => change({ sprint_id: id })}
              trigger={<Button variant="ghost">{t("issues.field.sprint")}</Button>}
            />
          )}
          <IconButton
            size="icon"
            label={t("issues.action.archive")}
            disabled={bulk.isPending}
            onClick={() => void run({ ids, action: "archive" }).catch(() => {})}
          >
            <Archive aria-hidden="true" />
          </IconButton>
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
        shortcut="Esc"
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
    </section>
  );
}
