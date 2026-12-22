import { type ReactNode, useState } from "react";
import { useArchiveDone, useIssueCount, useMoveAll } from "@/api/issues";
import { checksIssues } from "@/api/standards";
import type { ProjectDetail, Status } from "@/api/types";
import { LabeledChoice } from "@/components/choice";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { t } from "@/i18n";
import { errorMessage } from "@/lib/errors";
import { reportFailed } from "./bulk-result";
import { canChangeStatus } from "./lookup";

// Actions on every issue of a status. The server finds the issues, so they also reach those that
// the filters hide, and there is no limit on how many.

interface WholeStatusProps {
  project: ProjectDetail;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

/** The count as a sentence, or what stands in for it. */
function countText(
  count: ReturnType<typeof useIssueCount>,
  empty: string,
  describe: (count: number) => ReactNode,
): ReactNode {
  if (count.isError) return errorMessage(count.error);
  if (count.data === undefined) return t("common.loading");
  return count.data === 0 ? empty : describe(count.data);
}

export function ArchiveDoneDialog({
  project,
  status,
  ...dialog
}: WholeStatusProps & { status: Status }) {
  const archive = useArchiveDone(project.id);
  const query = { project_id: project.id, status_id: [status.id] };
  const count = useIssueCount(project.workspace_id, query, dialog.open);
  return (
    <ConfirmDialog
      {...dialog}
      destructive={false}
      title={t("issues.archiveAll.title", { status: status.name })}
      description={countText(count, t("issues.archiveAll.empty"), (found) =>
        t("issues.archiveAll.description", { count: found }),
      )}
      confirmLabel={t("issues.archiveAll.submit")}
      disabled={!count.data}
      onConfirm={async () => reportFailed(await archive.mutateAsync({ status_id: status.id }))}
    />
  );
}

/** Takes everything out of the backlog at once. Asks for the statuses where there is a choice. */
export function MoveAllDialog({ project, ...dialog }: WholeStatusProps) {
  const move = useMoveAll(project.id);
  const [chosenSource, setSource] = useState<string>();
  const [chosenTarget, setTarget] = useState<string>();

  const sources = project.statuses.filter((status) => status.category === "backlog");
  const source = sources.find((status) => status.id === chosenSource) ?? sources[0];
  const targets = project.statuses.filter(
    (status) =>
      (status.category === "todo" || status.category === "in_progress") &&
      source &&
      canChangeStatus(project, source.id, status.id),
  );
  const target = targets.find((status) => status.id === chosenTarget) ?? targets[0];

  const query = { project_id: project.id, status_id: source ? [source.id] : [] };
  const asks = dialog.open && source !== undefined;
  const count = useIssueCount(project.workspace_id, query, asks);
  const incomplete = useIssueCount(
    project.workspace_id,
    { ...query, standard: "incomplete" },
    asks && checksIssues(project),
  );
  const options = (statuses: Status[]) =>
    statuses.map((status) => ({ value: status.id, label: status.name }));

  return (
    <ConfirmDialog
      {...dialog}
      destructive={false}
      title={t("issues.moveAll.title")}
      description={
        <>
          <p>
            {target
              ? countText(count, t("issues.moveAll.empty"), (found) =>
                  t("issues.moveAll.description", { count: found }),
                )
              : t("common.error.transition")}
          </p>
          {Boolean(incomplete.data) && (
            <p className="mt-2">
              {t("issues.moveAll.incomplete", { count: incomplete.data ?? 0 })}
            </p>
          )}
        </>
      }
      confirmLabel={t("issues.moveAll.submit")}
      disabled={!count.data || !target}
      onConfirm={async () => {
        if (!source || !target) return;
        const statuses = { from_status_id: source.id, to_status_id: target.id };
        reportFailed(await move.mutateAsync(statuses));
      }}
    >
      {source && sources.length > 1 && (
        <LabeledChoice
          label={t("issues.moveAll.from")}
          value={source.id}
          options={options(sources)}
          onChange={setSource}
        />
      )}
      {target && targets.length > 1 && (
        <LabeledChoice
          label={t("issues.moveAll.to")}
          value={target.id}
          options={options(targets)}
          onChange={setTarget}
        />
      )}
    </ConfirmDialog>
  );
}
