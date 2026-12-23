import { useQueryClient } from "@tanstack/react-query";
import { type ComponentProps, useRef, useState } from "react";
import { toast } from "sonner";
import {
  useBulkIssues,
  useCloseDuplicate,
  useDeleteIssue,
  useRestoreIssue,
  useSimilarIssues,
  useUpdateIssue,
} from "@/api/issues";
import type { Issue } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { RemindDialog } from "@/features/planning/remind";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { reportFailed, trashToast, useTrashIssues } from "../bulk-result";
import { openIssue } from "../open-issue";
import { IssuePicker } from "../property-pickers";
import { ChangePicker, type IssueChange } from "./change-picker";
import { followIssue } from "./current";
import { type ChangeAction, sharedProject } from "./list";
import { findProject } from "./projects";
import type { Place } from "./request";
import { TemplateForm } from "./template-form";
import { TransferForm } from "./transfer-form";

/** An action that asks for something first. */
export interface IssueTask {
  action: ChangeAction | "duplicateOf" | "remind" | "template" | "transfer" | "trash";
  /** Only issues that the person can change, but for a reminder. */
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
  if (action === "remind") {
    return <RemindDialog open onOpenChange={onDone} about={{ kind: "issue", id: first.id }} />;
  }
  if (action === "template") {
    return (
      <Dialog open onOpenChange={onDone}>
        <DialogContent>
          <TemplateForm issue={first} onDone={onDone} />
        </DialogContent>
      </Dialog>
    );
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
  if (action === "duplicateOf") return <DuplicateTask issue={first} at={at} onDone={onDone} />;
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
      trigger={<PlaceHolder at={at} />}
    />
  );
}

/** Holds the place for a list. Nothing can be done with it. */
function PlaceHolder({ at, ...props }: { at: Place } & ComponentProps<"span">) {
  return (
    <span
      {...props}
      aria-hidden="true"
      className="pointer-events-none invisible fixed"
      style={{ left: at.x, top: at.y, width: at.width, height: at.height }}
    />
  );
}

/** Asks for the issue that goes on. The other one is linked to it and finished. */
function DuplicateTask({ issue, at, onDone }: { issue: Issue; at: Place; onDone: () => void }) {
  const similar = useSimilarIssues(issue.project_id, issue.title, issue.id);
  const close = useCloseDuplicate();
  return (
    <IssuePicker
      label={t("issues.duplicateOf.choose")}
      placeholder={t("issues.duplicateOf.choose")}
      exclude={[issue.id]}
      first={{
        label: t("issues.similar.title"),
        rest: t("issues.duplicateOf.latest"),
        // Without them the others still do.
        items: similar.isLoading ? undefined : (similar.data ?? []),
      }}
      onSelect={(other) => {
        if (!other) return;
        followIssue(issue.id);
        // A failure is shown as a toast by the query client.
        close.mutateAsync({ id: issue.id, of: other.id }).then(
          () =>
            toast.success(t("issues.duplicateOf.done", { key: issue.key, other: other.key }), {
              action: { label: t("issues.create.open"), onClick: () => openIssue(other.key) },
            }),
          () => {},
        );
      }}
      defaultOpen
      onOpenChange={(open) => !open && onDone()}
      trigger={<PlaceHolder at={at} />}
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
  const trashAll = useTrashIssues();
  const trashed = useRef(false);
  const [first] = issues;
  if (!first) return null;
  const count = issues.length;

  const trash = async () => {
    followIssue(first.id);
    if (count > 1) {
      await trashAll(issues.map(({ id }) => id));
    } else {
      await remove.mutateAsync({ id: first.id });
      toast.success(t("issues.trash.done", { key: first.key }), {
        id: trashToast([first.id]),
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
