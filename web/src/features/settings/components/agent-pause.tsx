import { useQueries } from "@tanstack/react-query";
import { useState } from "react";
import { usePauseAgent, useResumeAgent } from "@/api/agents";
import { issueListQuery } from "@/api/issues";
import type { AgentState, MemberUser } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { t } from "@/i18n";
import { CheckRow } from "./form";

interface AgentDialogProps {
  /** The dialog is open while there is one. */
  agent: MemberUser | null;
  onClose: () => void;
}

/** One that still waits for approval has not begun, so there is nothing to stop. */
const stoppable: AgentState[] = ["queued", "working", "waiting", "not_started", "quiet"];

/** How many issues of an agent are in these states, in every workspace of the person. */
function useAgentIssues(agentId: string | undefined, states: AgentState[]) {
  const { data: workspaces = [] } = useWorkspaces();
  return useQueries({
    queries: workspaces.map(({ id }) => ({
      ...issueListQuery(id, { assignee_id: [agentId ?? ""], agent_state: states, limit: 1 }),
      staleTime: 0,
      enabled: agentId !== undefined,
    })),
    combine: (lists) => ({
      isPending: lists.some((list) => list.isPending),
      // Without one of them the number would be wrong, and the dialog does without it.
      count: lists.some((list) => list.isError)
        ? undefined
        : lists.reduce((sum, list) => sum + (list.data?.total ?? 0), 0),
    }),
  });
}

/** Asks before all work of an own agent is stopped. */
export function PauseDialog({ agent, onClose }: AgentDialogProps) {
  const pause = usePauseAgent();
  const { count, isPending } = useAgentIssues(agent?.id, stoppable);
  return (
    <ConfirmDialog
      open={agent !== null}
      onOpenChange={onClose}
      title={t("settings.agents.stopAllTitle", { name: agent?.name ?? "" })}
      description={
        <div className="grid gap-2">
          {!isPending && count !== undefined && (
            <p>{t("settings.agents.stopAllCount", { count })}</p>
          )}
          <p>{t("settings.agents.stopAllHint")}</p>
        </div>
      }
      confirmLabel={t("settings.agents.stopAll")}
      destructive={false}
      disabled={isPending}
      onConfirm={() => pause.mutateAsync(agent?.id ?? "")}
    />
  );
}

/** Asks whether an own agent also goes on with the issues on which it was stopped. */
export function ResumeDialog({ agent, onClose }: AgentDialogProps) {
  const resume = useResumeAgent();
  const { count = 0, isPending } = useAgentIssues(agent?.id, ["stopped"]);
  const [declined, setDeclined] = useState(false);
  const close = () => {
    setDeclined(false);
    onClose();
  };
  return (
    <ConfirmDialog
      open={agent !== null}
      onOpenChange={close}
      title={t("settings.agents.resumeTitle", { name: agent?.name ?? "" })}
      description={t("settings.agents.resumeHint")}
      confirmLabel={t("settings.agents.resume")}
      destructive={false}
      disabled={isPending}
      onConfirm={() =>
        resume.mutateAsync({ id: agent?.id ?? "", startIssues: count > 0 && !declined })
      }
    >
      {count > 0 && (
        <CheckRow
          label={t("settings.agents.startIssues", { count })}
          checked={!declined}
          onChange={(on) => setDeclined(!on)}
        />
      )}
    </ConfirmDialog>
  );
}
