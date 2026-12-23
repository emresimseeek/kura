import { Archive, Bot, Trash2 } from "lucide-react";
import type { ReactNode } from "react";
import { useAccount } from "@/api/account";
import { useRestoreIssue, useUpdateIssue } from "@/api/issues";
import { useMembers } from "@/api/members";
import { canWriteProject } from "@/api/projects";
import type { IssueDetail, ProjectDetail } from "@/api/types";
import { useMinute } from "@/components/relative-time";
import { Button } from "@/components/ui/button";
import { ReminderLine } from "@/features/planning/remind";
import { t } from "@/i18n";
import { formatClockTime, formatRelative } from "@/lib/format";
import { formatElapsed } from "../duration";
import type { Lookup } from "../lookup";
import { AgentActions } from "./agent-actions";
import { OpenPlan } from "./plan";
import { OpenQuestion, OpenQuestionSkeleton } from "./question";

interface NoticeProps {
  icon: ReactNode;
  text: ReactNode;
  /** The buttons. They go below the text where there is no room beside it. */
  children?: ReactNode;
}

function Notice({ icon, text, children }: NoticeProps) {
  return (
    <div
      role="status"
      className="flex flex-wrap items-center gap-2 rounded-lg border bg-muted/50 px-3 py-2"
    >
      {/* The icon stands on the first line of the text. */}
      <div className="flex min-w-0 flex-1 basis-50 items-start gap-2 [&>svg]:mt-0.5 [&>svg]:size-4 [&>svg]:shrink-0">
        {icon}
        <div className="min-w-0 flex-1">{text}</div>
      </div>
      {children && <div className="ms-auto flex gap-2 empty:hidden">{children}</div>}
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
      <Notice icon={<Trash2 aria-hidden="true" />} text={t("issues.trash.notice")}>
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
        <Notice icon={<Archive aria-hidden="true" />} text={t("issues.archive.notice")}>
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
      <ReminderLine kind="issue" id={issue.id} />
      {issue.question?.state === "open" ? (
        issue.question.kind === "plan" ? (
          <OpenPlan plan={issue.question} lookup={lookup} writable={writable} />
        ) : (
          <OpenQuestion question={issue.question} lookup={lookup} writable={writable} />
        )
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
  const state = issue.agent_state;
  const name = agent?.name ?? t("common.agent");
  const isOwner = agent?.owner_id === account.id;
  const owner = lookup.user(agent?.owner_id ?? null)?.name ?? t("common.unknownUser");
  useMinute();
  if (!state) return null;

  const { run, stop } = issue;
  const text = () => {
    const seconds = run ? (Date.now() - run.started_at) / 1000 : 0;
    if (state === "needs_approval" && !isOwner) {
      return t("issues.agent.waitsFor", { name, owner });
    }
    if (state === "stopped" && stop) {
      return t(stop.handover ? "issues.agent.stoppedLeft" : "issues.agent.stoppedBy", {
        name: lookup.user(stop.by)?.name ?? t("common.unknownUser"),
        time: formatClockTime(stop.at),
      });
    }
    if (state === "working" && seconds >= 60) {
      return t("issues.agent.workingFor", { name, time: formatElapsed(seconds) });
    }
    return t(`issues.agent.about.${state}`, {
      name,
      when: formatRelative(issue.agent_seen_at ?? issue.updated_at),
    });
  };

  return (
    <Notice
      icon={<Bot aria-hidden="true" />}
      text={
        <>
          <p>{text()}</p>
          {run?.line && run.line_at !== null && (state === "working" || state === "quiet") && (
            // The words of a program, so they stand as a quotation with their time.
            <p className="text-muted-foreground wrap-anywhere">
              {`“${run.line}” `}
              <time
                dateTime={new Date(run.line_at).toISOString()}
                className="whitespace-nowrap text-xs tabular-nums"
              >
                {formatClockTime(run.line_at)}
              </time>
            </p>
          )}
        </>
      }
    >
      {(state === "needs_approval" ? isOwner : writable) && (
        <AgentActions issueId={issue.id} state={state} />
      )}
    </Notice>
  );
}
