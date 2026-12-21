import { useNavigate } from "@tanstack/react-router";
import {
  Archive,
  ArchiveRestore,
  ArrowRightLeft,
  Bell,
  BellOff,
  Ellipsis,
  Link2,
  Trash2,
} from "lucide-react";
import { use, useState } from "react";
import { toast } from "sonner";
import { isApiError } from "@/api/client";
import {
  useDeleteIssue,
  useRestoreIssue,
  useTransferIssue,
  useUpdateIssue,
  useWatch,
} from "@/api/issues";
import { canWriteProject, useProjectDetail, useProjects } from "@/api/projects";
import type { IssueDetail } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { ProjectIcon } from "@/components/project-icon";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { DuplicateIssueItem } from "@/features/issue-extras";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { copyText } from "@/lib/clipboard";
import { openIssue } from "../open-issue";
import { OptionPicker } from "../picker";
import { SurfaceContext } from "./parts";

/** Shows another issue where this one is shown now. */
function useShowIssue(): (key: string) => void {
  const surface = use(SurfaceContext);
  const workspace = useWorkspace();
  const navigate = useNavigate();
  return (key) => {
    if (surface === "panel") openIssue(key);
    else void navigate({ to: "/w/$slug/issue/$key", params: { slug: workspace.slug, key } });
  };
}

interface IssueActionsProps {
  issue: IssueDetail;
  editable: boolean;
  /** Runs after the issue went to the trash. */
  onTrashed?: () => void;
}

/** Copy link, watch and everything that concerns the issue as a whole. */
export function IssueActions({ issue, editable, onTrashed }: IssueActionsProps) {
  const workspace = useWorkspace();
  const show = useShowIssue();
  const watch = useWatch(issue.id);
  const update = useUpdateIssue();
  const remove = useDeleteIssue();
  const restore = useRestoreIssue();
  const [dialog, setDialog] = useState<"transfer" | "trash" | null>(null);

  const copyLink = async () => {
    const copied = await copyText(
      `${window.location.origin}/w/${workspace.slug}/issue/${issue.key}`,
    );
    if (copied) toast.success(t("issues.action.linkCopied"));
    else toast.error(t("common.copyFailed"));
  };
  const trash = async () => {
    await remove.mutateAsync({ id: issue.id });
    toast.success(t("issues.trash.done", { key: issue.key }), {
      action: { label: t("issues.action.undo"), onClick: () => restore.mutate(issue.id) },
    });
    onTrashed?.();
  };

  return (
    <>
      <IconButton
        label={t(issue.watching ? "issues.action.unwatch" : "issues.action.watch")}
        aria-pressed={issue.watching}
        disabled={watch.isPending}
        onClick={() => watch.mutate(!issue.watching)}
      >
        {issue.watching ? <Bell aria-hidden="true" /> : <BellOff aria-hidden="true" />}
      </IconButton>
      <IconButton label={t("issues.action.copyLink")} onClick={() => void copyLink()}>
        <Link2 aria-hidden="true" />
      </IconButton>
      {editable && (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="ghost" size="icon-sm" aria-label={t("common.actions")}>
              <Ellipsis aria-hidden="true" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-56">
            <DuplicateIssueItem issueId={issue.id} onDuplicated={(copy) => show(copy.key)} />
            <DropdownMenuItem onSelect={() => setDialog("transfer")}>
              <ArrowRightLeft aria-hidden="true" />
              {t("issues.action.transfer")}
            </DropdownMenuItem>
            <DropdownMenuItem
              onSelect={() => update.mutate({ id: issue.id, archived: issue.archived_at === null })}
            >
              {issue.archived_at === null ? (
                <Archive aria-hidden="true" />
              ) : (
                <ArchiveRestore aria-hidden="true" />
              )}
              {t(issue.archived_at === null ? "issues.action.archive" : "issues.action.unarchive")}
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem variant="destructive" onSelect={() => setDialog("trash")}>
              <Trash2 aria-hidden="true" />
              {t("issues.action.trash")}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      )}
      <Dialog open={dialog === "transfer"} onOpenChange={(open) => !open && setDialog(null)}>
        <DialogContent>
          <TransferForm
            issue={issue}
            onDone={(key) => {
              setDialog(null);
              show(key);
            }}
          />
        </DialogContent>
      </Dialog>
      <ConfirmDialog
        open={dialog === "trash"}
        onOpenChange={(open) => !open && setDialog(null)}
        title={t("issues.trash.title", { key: issue.key })}
        description={t("issues.trash.description")}
        confirmLabel={t("issues.action.trash")}
        onConfirm={trash}
      />
    </>
  );
}

function TransferForm({ issue, onDone }: { issue: IssueDetail; onDone: (key: string) => void }) {
  const workspace = useWorkspace();
  const projects = useProjects(workspace.id);
  const transfer = useTransferIssue();
  const [target, setTarget] = useState("");
  const others = (projects.data ?? []).filter(
    (project) => project.id !== issue.project_id && canWriteProject(project),
  );
  const chosen = others.find((project) => project.id === target);
  // The standards of the other project hold there, and its backlog takes what is incomplete.
  const refused = isApiError(transfer.error, "standard_unmet");
  const there = useProjectDetail(refused ? target : undefined).data;
  const backlog = there?.statuses.find((status) => status.category === "backlog");
  const send = (status_id?: string) =>
    transfer.mutate(
      { id: issue.id, project_id: target, status_id },
      { onSuccess: (moved) => onDone(moved.key) },
    );

  return (
    <form
      className="grid gap-4"
      onSubmit={(event) => {
        event.preventDefault();
        send();
      }}
    >
      <DialogHeader>
        <DialogTitle>{t("issues.transfer.title", { key: issue.key })}</DialogTitle>
        <DialogDescription>{t("issues.transfer.description")}</DialogDescription>
      </DialogHeader>
      {projects.data && others.length === 0 ? (
        <p>{t("issues.transfer.empty")}</p>
      ) : (
        <OptionPicker
          label={t("issues.field.project")}
          options={others.map((project) => ({
            value: project.id,
            label: project.name,
            icon: <ProjectIcon project={project} />,
          }))}
          value={[target]}
          onChange={([next = ""]) => {
            transfer.reset();
            setTarget(next);
          }}
          trigger={
            <Button
              variant="outline"
              className="justify-start font-normal"
              aria-label={`${t("issues.field.project")}: ${chosen?.name ?? t("common.none")}`}
            >
              {chosen && <ProjectIcon project={chosen} />}
              <span className="truncate">{chosen?.name ?? t("issues.transfer.choose")}</span>
            </Button>
          }
        />
      )}
      <FormError
        error={projects.error ?? transfer.error}
        messages={{ in_use: t("issues.transfer.hasChildren") }}
      />
      <DialogFooter>
        {backlog && (
          <Button
            type="button"
            variant="outline"
            disabled={transfer.isPending}
            onClick={() => send(backlog.id)}
          >
            {t("standards.transfer.toBacklog", { status: backlog.name })}
          </Button>
        )}
        <Button type="submit" pending={transfer.isPending} disabled={!chosen}>
          {t("issues.transfer.submit")}
        </Button>
      </DialogFooter>
    </form>
  );
}
