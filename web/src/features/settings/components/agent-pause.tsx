import { useQueries } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { usePauseAgent, useResumeAgent } from "@/api/agents";
import { issueListQuery } from "@/api/issues";
import { namesOf } from "@/api/members";
import type { IssueQuery, Member, MemberUser } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Line, Loading } from "@/components/skeletons";
import { useKept } from "@/hooks/use-kept";
import { t } from "@/i18n";
import { listText } from "@/lib/format";
import { personName } from "@/lib/person";
import { CheckRow } from "./form";

interface AgentDialogProps {
  /** The dialog is open while there is one. */
  agent: MemberUser | null;
  /** Of the workspace. The programs of the agent are found among them. */
  members: Member[];
  onClose: () => void;
}

/** Not finished. One that still waits for approval has not begun, so there is nothing to stop. */
const stoppable: IssueQuery = {
  category: ["backlog", "todo", "in_progress"],
  agent_state: ["none", "queued", "working", "waiting", "not_started", "quiet"],
};
const stopped: IssueQuery = { agent_state: ["stopped"] };

/** While the dialog fades out it still says what it said. */
const useShown = (agent: MemberUser | null) => useKept(agent, isClosed);
const isClosed = (_: MemberUser | null, next: MemberUser | null) => next === null;

/** Holds the place of the number of issues, so that the dialog does not grow. */
const countLoads = (
  <Loading>
    <Line width="60%" />
  </Loading>
);

/**
 * How many issues an agent and its programs have in this state, in every workspace of the person.
 * Counted while the dialog asks, not while its answer changes the number.
 */
function useAgentIssues(accounts: (MemberUser | null)[], asks: boolean, query: IssueQuery) {
  const { data: workspaces = [] } = useWorkspaces();
  return useQueries({
    queries: workspaces.map(({ id }) => ({
      ...issueListQuery(id, {
        ...query,
        assignee_id: accounts.map((user) => user?.id ?? ""),
        limit: 1,
      }),
      staleTime: 0,
      enabled: asks,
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
export function PauseDialog({ agent, members, onClose }: AgentDialogProps) {
  const open = agent !== null;
  const pause = usePauseAgent();
  const shown = useShown(agent);
  const names = namesOf(members, shown?.id);
  const { count, isPending } = useAgentIssues(
    [shown, ...names],
    open && !pause.isPending,
    stoppable,
  );
  return (
    <ConfirmDialog
      open={open}
      onOpenChange={onClose}
      title={t("settings.agents.stopAllTitle", { name: shown?.name ?? "" })}
      description={
        <div className="grid gap-2">
          {isPending
            ? countLoads
            : count !== undefined && (
                <p>
                  {count > 0
                    ? t("settings.agents.stopAllCount", { count })
                    : t("settings.agents.stopAllNone")}
                </p>
              )}
          {names.length > 0 && (
            <p>
              {t("settings.agents.stopsNames", {
                names: listText(names.map((user) => personName(user))),
              })}
            </p>
          )}
          <p>{t("settings.agents.stopAllHint")}</p>
        </div>
      }
      confirmLabel={t("settings.agents.stopAll")}
      destructive={false}
      disabled={isPending}
      onConfirm={() => pause.mutateAsync(shown?.id ?? "")}
    />
  );
}

/** Asks whether an own agent also goes on with the issues on which it was stopped. */
export function ResumeDialog({ agent, members, onClose }: AgentDialogProps) {
  const open = agent !== null;
  const resume = useResumeAgent();
  const shown = useShown(agent);
  const { count, isPending } = useAgentIssues(
    [shown, ...namesOf(members, shown?.id)],
    open && !resume.isPending,
    stopped,
  );
  const [declined, setDeclined] = useState(false);
  useEffect(() => {
    if (open) setDeclined(false);
  }, [open]);
  return (
    <ConfirmDialog
      open={open}
      onOpenChange={onClose}
      title={t("settings.agents.resumeTitle", { name: shown?.name ?? "" })}
      description={t("settings.agents.resumeHint")}
      confirmLabel={t("settings.agents.resume")}
      destructive={false}
      disabled={isPending}
      onConfirm={() =>
        resume.mutateAsync({ id: shown?.id ?? "", startIssues: Boolean(count) && !declined })
      }
    >
      {isPending ? (
        countLoads
      ) : count ? (
        <CheckRow
          label={t("settings.agents.startIssues", { count })}
          checked={!declined}
          onChange={(on) => setDeclined(!on)}
        />
      ) : (
        count === 0 && <p>{t("settings.agents.startNone")}</p>
      )}
    </ConfirmDialog>
  );
}
