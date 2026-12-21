import { useQueryClient } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { toast } from "sonner";
import { useBulkIssues, useDeleteIssue, useRestoreIssue, useUpdateIssue } from "@/api/issues";
import type { Issue } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { reportFailed } from "../bulk-result";
import { ChangePicker, type IssueChange } from "./change-picker";
import { followIssue } from "./current";
import { type ChangeAction, sharedProject } from "./list";
import { findProject } from "./projects";
import type { Place } from "./request";
import { TransferForm } from "./transfer-form";

/** An action that asks for something first. */
export interface IssueTask {
  action: ChangeAction | "transfer" | "trash";
  /** Only issues that the person can change. */
  issues: Issue[];
  at: Place;
}

interface IssueTaskViewProps {
  task: IssueTask;
  onDone: () => void;
  onTrashed: (issues: Issue[]) => void;
  onTransferred: (issue: Issue, moved: Issue) => void;
}

export default function IssueTaskView({
  task: { action, issues, at },
  onDone,
  onTrashed,
  onTransferred,
}: IssueTaskViewProps) {
  const [first] = issues;
  if (!first) return null;
  if (action === "trash") {
    return <TrashDialog issues={issues} onDone={onDone} onTrashed={onTrashed} />;
  }
  if (action === "transfer") {
    return (
      <Dialog open onOpenChange={onDone}>
        <DialogContent>
          <TransferForm
            issue={first}
            onDone={(moved) => {
              onDone();
              onTransferred(first, moved);
            }}
          />
        </DialogContent>
      </Dialog>
    );
  }
  return <ChangeTask action={action} issues={issues} at={at} onDone={onDone} />;
}

function ChangeTask({
  action,
  issues: given,
  at,
  onDone,
}: {
  action: ChangeAction;
  issues: Issue[];
  at: Place;
  onDone: () => void;
}) {
  const workspace = useWorkspace();
  const queryClient = useQueryClient();
  const update = useUpdateIssue();
  const bulk = useBulkIssues();
  // The list of labels stays open, so what it changed counts for the next choice.
  const [issues, setIssues] = useState(given);

  const change = (input: IssueChange) => {
    const [first] = issues;
    if (first) followIssue(first.id);
    const { add_label_ids: added, remove_label_ids: removed = [] } = input;
    if (added) {
      setIssues((all) =>
        all.map((issue) => ({
          ...issue,
          label_ids: [...new Set([...issue.label_ids, ...added])].filter(
            (id) => !removed.includes(id),
          ),
        })),
      );
    }
    // A failure is shown as a toast by the query client.
    if (first && issues.length === 1) update.mutate({ id: first.id, ...input });
    else {
      bulk
        .mutateAsync({ ids: issues.map((issue) => issue.id), change: input })
        .then(reportFailed, () => {});
    }
  };

  return (
    <ChangePicker
      action={action}
      issues={issues}
      project={sharedProject(issues, findProject(queryClient))}
      workspaceId={workspace.id}
      onChange={change}
      defaultOpen
      onOpenChange={(open) => !open && onDone()}
      trigger={
        // Holds the place for the list. Nothing can be done with it.
        <span
          aria-hidden="true"
          className="pointer-events-none invisible fixed"
          style={{ left: at.x, top: at.y, width: at.width, height: at.height }}
        />
      }
    />
  );
}

function TrashDialog({
  issues,
  onDone,
  onTrashed,
}: {
  issues: Issue[];
  onDone: () => void;
  onTrashed: (issues: Issue[]) => void;
}) {
  const remove = useDeleteIssue();
  const restore = useRestoreIssue();
  const bulk = useBulkIssues();
  const trashed = useRef(false);
  const [first] = issues;
  if (!first) return null;
  const count = issues.length;

  const trash = async () => {
    followIssue(first.id);
    if (count > 1) {
      reportFailed(await bulk.mutateAsync({ ids: issues.map(({ id }) => id), action: "delete" }));
    } else {
      await remove.mutateAsync({ id: first.id });
      toast.success(t("issues.trash.done", { key: first.key }), {
        action: { label: t("issues.action.undo"), onClick: () => restore.mutate(first.id) },
      });
    }
    trashed.current = true;
  };

  return (
    <ConfirmDialog
      open
      onOpenChange={() => {
        onDone();
        if (trashed.current) onTrashed(issues);
      }}
      title={
        count > 1
          ? t("issues.bulk.trashTitle", { count })
          : t("issues.trash.title", { key: first.key })
      }
      description={t("issues.trash.description")}
      confirmLabel={t("issues.action.trash")}
      onConfirm={trash}
    />
  );
}
