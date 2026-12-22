import { Archive, Bot, Trash2 } from "lucide-react";
import type { ReactNode } from "react";
import { useAccount } from "@/api/account";
import { useAgentAction, useRestoreIssue, useUpdateIssue } from "@/api/issues";
import { useMembers } from "@/api/members";
import { canWriteProject } from "@/api/projects";
import type { IssueDetail, ProjectDetail } from "@/api/types";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { formatRelative } from "@/lib/format";
import type { Lookup } from "../lookup";
import { OpenQuestion, OpenQuestionSkeleton } from "./question";

function Notice({ icon, children }: { icon: ReactNode; children: ReactNode }) {
  return (
    <div
      role="status"
      className="flex flex-wrap items-center gap-2 rounded-lg border bg-muted/50 px-3 py-2 [&>svg]:size-4 [&>svg]:shrink-0"
    >
      {icon}
      {children}
    </div>
  );
}

interface NoticesProps {
  issue: IssueDetail;
  project: ProjectDetail;
  lookup: Lookup;
  /** False while only what a list knows of the issue is there. */
  complete: boolean;
}

/** What stands in the way of working on the issue, with the button that changes it. */
export function Notices({ issue, project, lookup, complete }: NoticesProps) {
  const restore = useRestoreIssue();
  const update = useUpdateIssue();
  const writable = canWriteProject(project);

  if (issue.deleted_at !== null) {
    return (
      <Notice icon={<Trash2 aria-hidden="true" />}>
        <p className="min-w-0 flex-1">{t("issues.trash.notice")}</p>
        {writable && (
          <Button
            variant="outline"
            size="sm"
            pending={restore.isPending}
            onClick={() => restore.mutate(issue.id)}
          >
            {t("issues.trash.restore")}
          </Button>
        )}
      </Notice>
    );
  }
  return (
    <>
      {issue.archived_at !== null && (
        <Notice icon={<Archive aria-hidden="true" />}>
          <p className="min-w-0 flex-1">{t("issues.archive.notice")}</p>
          {writable && (
            <Button
              variant="outline"
              size="sm"
              pending={update.isPending}
              onClick={() => update.mutate({ id: issue.id, archived: false })}
            >
              {t("issues.action.unarchive")}
            </Button>
          )}
        </Notice>
      )}
      {issue.question?.state === "open" ? (
        <OpenQuestion question={issue.question} lookup={lookup} writable={writable} />
      ) : issue.agent_state === "waiting" && !complete ? (
        <OpenQuestionSkeleton />
      ) : (
        issue.agent_state && <AgentNotice issue={issue} lookup={lookup} writable={writable} />
      )}
    </>
  );
}

function AgentNotice({
  issue,
  lookup,
  writable,
}: Omit<NoticesProps, "project" | "complete"> & { writable: boolean }) {
  const account = useAccount();
  const members = useMembers(lookup.workspaceId).data;
  const agent = members?.find((member) => member.user.id === issue.assignee_id)?.user;
  const act = useAgentAction();
  const state = issue.agent_state;
  const name = agent?.name ?? t("common.agent");
  const isOwner = agent?.owner_id === account.id;
  const owner = lookup.user(agent?.owner_id ?? null)?.name ?? t("common.unknownUser");
  if (!state) return null;
  const stopped = state === "not_started" || state === "quiet";

  return (
    <Notice icon={<Bot aria-hidden="true" />}>
      <p className="min-w-0 flex-1 basis-44">
        {state === "needs_approval" && !isOwner
          ? t("issues.agent.waitsFor", { name, owner })
          : t(`issues.agent.about.${state}`, {
              name,
              when: formatRelative(issue.agent_seen_at ?? issue.updated_at),
            })}
      </p>
      {state === "needs_approval" && isOwner && (
        <Button
          variant="outline"
          size="sm"
          pending={act.isPending}
          onClick={() => act.mutate({ id: issue.id, action: "approve" })}
        >
          {t("issues.agent.approve")}
        </Button>
      )}
      {(state === "queued" || stopped) && writable && (
        // Together they go below the text where there is no room beside it.
        <div className="ms-auto flex gap-2">
          <Button
            variant="outline"
            size="sm"
            disabled={act.isPending}
            pending={act.isPending && act.variables.action === "resend"}
            onClick={() => act.mutate({ id: issue.id, action: "resend" })}
          >
            {t(stopped ? "issues.agent.again" : "issues.agent.resend")}
          </Button>
          {stopped && (
            <Button
              variant="outline"
              size="sm"
              title={t("issues.agent.takeBackHint")}
              disabled={act.isPending}
              pending={act.isPending && act.variables.action === "take-back"}
              onClick={() => act.mutate({ id: issue.id, action: "take-back" })}
            >
              {t("issues.agent.takeBack")}
            </Button>
          )}
        </div>
      )}
    </Notice>
  );
}
