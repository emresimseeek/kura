import { Archive, Bot, Trash2 } from "lucide-react";
import type { ReactNode } from "react";
import { useAccount } from "@/api/account";
import { useAgentAction, useRestoreIssue, useUpdateIssue } from "@/api/issues";
import { useMembers } from "@/api/members";
import { canWriteProject } from "@/api/projects";
import type { IssueDetail, ProjectDetail } from "@/api/types";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import type { Lookup } from "../lookup";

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
}

/** What stands in the way of working on the issue, with the button that changes it. */
export function Notices({ issue, project, lookup }: NoticesProps) {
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
      {issue.agent_state && <AgentNotice issue={issue} lookup={lookup} writable={writable} />}
    </>
  );
}

function AgentNotice({
  issue,
  lookup,
  writable,
}: Omit<NoticesProps, "project"> & { writable: boolean }) {
  const account = useAccount();
  const members = useMembers(lookup.workspaceId).data;
  const agent = members?.find((member) => member.user.id === issue.assignee_id)?.user;
  const act = useAgentAction();
  const state = issue.agent_state;
  const name = agent?.name ?? t("common.agent");
  const isOwner = agent?.owner_id === account.id;
  const owner = lookup.user(agent?.owner_id ?? null)?.name ?? t("common.unknownUser");
  if (!state) return null;

  return (
    <Notice icon={<Bot aria-hidden="true" />}>
      <p className="min-w-0 flex-1">
        {state === "needs_approval" && !isOwner
          ? t("issues.agent.waitsFor", { name, owner })
          : t(`issues.agent.about.${state}`, { name })}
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
      {(state === "not_started" || state === "queued") && writable && (
        <Button
          variant="outline"
          size="sm"
          pending={act.isPending}
          onClick={() => act.mutate({ id: issue.id, action: "resend" })}
        >
          {t("issues.agent.resend")}
        </Button>
      )}
    </Notice>
  );
}
