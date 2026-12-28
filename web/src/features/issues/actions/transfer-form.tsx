import { useState } from "react";
import { isApiError } from "@/api/client";
import { useTransferIssue } from "@/api/issues";
import { canWriteProject, useProjectDetail, useProjects } from "@/api/projects";
import type { Issue } from "@/api/types";
import { FormError } from "@/components/error-state";
import { ProjectIcon } from "@/components/project-icon";
import { Button } from "@/components/ui/button";
import {
  DialogBody,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { useWorkspace } from "@/features/shell";
import { useBeforeDone } from "@/features/standards";
import { t } from "@/i18n";
import { OptionPicker } from "../picker";

interface TransferFormProps {
  issue: Issue;
  onDone: (moved: Issue) => void;
}

export function TransferForm({ issue, onDone }: TransferFormProps) {
  const workspace = useWorkspace();
  const projects = useProjects(workspace.id);
  const transfer = useTransferIssue();
  const [target, setTarget] = useState("");
  const [backlogAction, setBacklogAction] = useState<{ id: string; name: string } | null>(null);
  const beforeDone = useBeforeDone();
  const others = (projects.data ?? []).filter(
    (project) => project.id !== issue.project_id && canWriteProject(project),
  );
  const chosen = others.find((project) => project.id === target);
  // The standards of the other project hold there, and its backlog takes what is incomplete.
  const refused = isApiError(transfer.error, "standard_unmet");
  const there = useProjectDetail(refused ? target : undefined).data;
  const backlog = there?.statuses.find((status) => status.category === "backlog");
  const sendingToBacklog = transfer.isPending && Boolean(transfer.variables.status_id);
  const shownBacklog = sendingToBacklog ? backlogAction : backlog;
  const send = (toBacklog?: { id: string; name: string }) => {
    setBacklogAction(toBacklog ?? null);
    transfer.mutate(
      {
        id: issue.id,
        project_id: target,
        status_id: toBacklog?.id,
        done_reason: beforeDone.reason,
      },
      {
        onSuccess: onDone,
        onError: beforeDone.onError,
        onSettled: () => setBacklogAction(null),
      },
    );
  };

  return (
    <form
      className="contents"
      onSubmit={(event) => {
        event.preventDefault();
        send();
      }}
    >
      <DialogHeader>
        <DialogTitle>{t("issues.transfer.title", { key: issue.key })}</DialogTitle>
        <DialogDescription>{t("issues.transfer.description")}</DialogDescription>
      </DialogHeader>
      <DialogBody>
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
              beforeDone.clear();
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
        {beforeDone.field}
      </DialogBody>
      <FormError
        error={projects.error ?? (isApiError(transfer.error, "done_unmet") ? null : transfer.error)}
        messages={{ in_use: t("issues.transfer.hasChildren") }}
      />
      <DialogFooter>
        {/* An agent gets nothing incomplete, not even there. */}
        {shownBacklog && (
          <Button
            type="button"
            variant="outline"
            pending={sendingToBacklog}
            disabled={transfer.isPending}
            onClick={() => send(shownBacklog)}
          >
            {t("standards.transfer.toBacklog", { status: shownBacklog.name })}
          </Button>
        )}
        <Button
          type="submit"
          pending={transfer.isPending && !sendingToBacklog}
          disabled={!chosen || transfer.isPending}
        >
          {t("issues.transfer.submit")}
        </Button>
      </DialogFooter>
    </form>
  );
}
