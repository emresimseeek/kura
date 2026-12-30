import { Link } from "@tanstack/react-router";
import { Archive, Bot, GitPullRequest, Trash2 } from "lucide-react";
import { type ReactNode, useState } from "react";
import { useAccount } from "@/api/account";
import { useRestoreIssue, useUpdateIssue } from "@/api/issues";
import { useMembers } from "@/api/members";
import { canManageProject, canWriteProject } from "@/api/projects";
import { useRetryJob } from "@/api/runners";
import type { AgentState, IssueDetail, IssueMergeHold, ProjectDetail } from "@/api/types";
import { useMinute } from "@/components/relative-time";
import { Blank, Line, Loading } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { jobStateLabel, jobWaitText } from "@/features/agents/status";
import {
  AllowPathDialog,
  ChooseRepoDialog,
  FreshRetryDialog,
  WaitCauseAction,
} from "@/features/agents/wait-cause-actions";
import { ReminderLine } from "@/features/planning/remind";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatClockTime, formatRelative } from "@/lib/format";
import { personName } from "@/lib/person";
import { formatElapsed } from "../duration";
import type { Lookup } from "../lookup";
import { AgentActions } from "./agent-actions";
import { OpenPlan } from "./plan";
import { OpenQuestion, OpenQuestionSkeleton } from "./question";

const noticeClass = "flex flex-wrap items-center gap-2 rounded-lg border bg-muted/50 px-3 py-2";
/** The icon stands on the first line of the text. */
const noticeTextClass =
  "flex min-w-0 flex-1 basis-50 items-start gap-2 [&>svg]:mt-0.5 [&>svg]:size-4 [&>svg]:shrink-0";
const noticeButtonsClass = "ms-auto flex gap-2 empty:hidden";

interface NoticeProps {
  icon: ReactNode;
  text: ReactNode;
  /** The buttons. They go below the text where there is no room beside it. */
  children?: ReactNode;
}

function Notice({ icon, text, children }: NoticeProps) {
  return (
    <div role="status" className={noticeClass}>
      <div className={noticeTextClass}>
        {icon}
        <div className="min-w-0 flex-1">{text}</div>
      </div>
      {children && <div className={noticeButtonsClass}>{children}</div>}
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
      {issue.path_overlaps && issue.path_overlaps.length > 0 && (
        <p className="text-muted-foreground text-xs wrap-anywhere">
          {t("agents.run.pathOverlap", {
            items: issue.path_overlaps
              .map((ov) => {
                const who = ov.issue_key
                  ? ov.pr_number
                    ? `${ov.issue_key} (#${ov.pr_number})`
                    : ov.issue_key
                  : ov.pr_number
                    ? `#${ov.pr_number}`
                    : "";
                return `${who} (${ov.count})`;
              })
              .join(", "),
          })}
        </p>
      )}
      {issue.question?.state === "open" ? (
        issue.question.kind === "plan" ? (
          <OpenPlan plan={issue.question} lookup={lookup} writable={writable} />
        ) : (
          <OpenQuestion
            key={issue.question.id}
            question={issue.question}
            lookup={lookup}
            writable={writable}
          />
        )
      ) : issue.agent_state === "waiting" && !complete ? (
        <OpenQuestionSkeleton />
      ) : !complete && saysMore(issue.agent_state) ? (
        <AgentNoticeSkeleton state={issue.agent_state} writable={writable} />
      ) : (
        (issue.agent_state || issue.job) && (
          <AgentNotice issue={issue} project={project} lookup={lookup} writable={writable} />
        )
      )}
      {issue.merge_hold && <MergeHoldNotice hold={issue.merge_hold} lookup={lookup} />}
    </>
  );
}

/** Since when an agent works, what it says and who stopped it is not in a list. */
const saysMore = (state: AgentState | null) =>
  state === "working" || state === "quiet" || state === "stopped";

/** As high as the usual notice, with a second line for the words of the agent or of the stop. */
function AgentNoticeSkeleton({ state, writable }: { state: AgentState | null; writable: boolean }) {
  const labels =
    state === "working"
      ? [t("issues.agent.stop")]
      : [t("issues.agent.again"), t("issues.agent.takeBack")];
  return (
    <Loading className={noticeClass}>
      <div className={noticeTextClass}>
        <Bot aria-hidden="true" />
        <div className="min-w-0 flex-1">
          <Line width="70%" />
          <Line width="45%" />
        </div>
      </div>
      {writable && (
        <div className={noticeButtonsClass}>
          {labels.map((label) => (
            <Blank key={label}>
              <Button variant="outline" size="sm">
                {label}
              </Button>
            </Blank>
          ))}
        </div>
      )}
    </Loading>
  );
}

function MergeHoldNotice({ hold, lookup }: { hold: IssueMergeHold; lookup: Lookup }) {
  useMinute();
  const head = hold.head_sha.slice(0, 7);
  const when = hold.next_wake_at != null ? formatRelative(hold.next_wake_at) : "";
  const holder = hold.held_by ? lookup.user(hold.held_by) : null;
  const heldLine =
    (hold.kind === "release" || hold.kind === "reason") && holder && hold.held_at != null
      ? t("agents.run.mergeHold.by", {
          name: personName(holder),
          when: formatRelative(hold.held_at),
        })
      : "";

  let summary: string;
  switch (hold.kind) {
    case "release":
      summary = hold.reason
        ? t("agents.run.mergeHold.releaseReason", {
            pr: hold.pr_number,
            head,
            release: hold.wait_release_name || "—",
            reason: hold.reason,
          })
        : t("agents.run.mergeHold.release", {
            pr: hold.pr_number,
            head,
            release: hold.wait_release_name || "—",
          });
      break;
    case "reason":
      summary = when
        ? t("agents.run.mergeHold.reasonNext", {
            pr: hold.pr_number,
            head,
            reason: hold.reason || "—",
            when,
          })
        : t("agents.run.mergeHold.reason", {
            pr: hold.pr_number,
            head,
            reason: hold.reason || "—",
          });
      break;
    case "follow":
      summary = t("agents.run.mergeHold.follow", { pr: hold.pr_number, head });
      break;
    case "retry":
      if (when) {
        summary = hold.reason
          ? t("agents.run.mergeHold.retryWhenReason", {
              pr: hold.pr_number,
              head,
              when,
              reason: hold.reason,
            })
          : t("agents.run.mergeHold.retryWhen", { pr: hold.pr_number, head, when });
      } else {
        summary = hold.reason
          ? t("agents.run.mergeHold.retryPendingReason", {
              pr: hold.pr_number,
              head,
              reason: hold.reason,
            })
          : t("agents.run.mergeHold.retryPending", { pr: hold.pr_number, head });
      }
      break;
    case "stopped":
      summary = t("agents.run.mergeHold.stopped", { pr: hold.pr_number, head });
      break;
    default:
      summary = t("agents.run.mergeHold.exhausted", {
        pr: hold.pr_number,
        head,
        tries: hold.auto_tries,
        max: hold.max_auto_tries,
      });
  }

  return (
    <Notice
      icon={<GitPullRequest aria-hidden="true" />}
      text={
        <>
          <p className="wrap-anywhere">{summary}</p>
          {heldLine && <p className="text-muted-foreground text-xs wrap-anywhere">{heldLine}</p>}
        </>
      }
    />
  );
}

function AgentNotice({
  issue,
  project,
  lookup,
  writable,
}: Omit<NoticesProps, "complete"> & { writable: boolean }) {
  const { slug } = useWorkspace();
  const account = useAccount();
  const members = useMembers(lookup.workspaceId).data;
  const agent = members?.find((member) => member.user.id === issue.assignee_id)?.user;
  const state = issue.agent_state;
  const job = issue.job ?? null;
  const name = agent ? personName(agent) : t("common.agent");
  const bareName = agent?.name ?? t("common.agent");
  const isOwner = agent?.owner_id === account.id;
  const owner = lookup.user(agent?.owner_id ?? null)?.name ?? t("common.unknownUser");
  const paused = state === "stopped" && Boolean(agent?.paused_at);
  const canManage = canManageProject(project);
  const retry = useRetryJob();
  const [freshOpen, setFreshOpen] = useState(false);
  const [allowPathOpen, setAllowPathOpen] = useState(false);
  const [chooseRepoOpen, setChooseRepoOpen] = useState(false);
  useMinute();
  if (!state && !job) return null;

  const waitText = job ? jobWaitText(job) : "";
  const canFreshRetry =
    writable &&
    Boolean(
      job &&
        (job.state === "waiting" ||
          job.state === "failed" ||
          job.state === "stopped" ||
          job.state === "canceled"),
    );

  const { run, stop } = issue;
  const text = () => {
    if (!state) {
      return job ? t("agents.run.issueStatus", { state: jobStateLabel(job) }) : null;
    }
    const seconds = run ? (Date.now() - run.started_at) / 1000 : 0;
    if (state === "needs_approval" && !isOwner) {
      return t("issues.agent.waitsFor", { name: bareName, owner });
    }
    if (state === "stopped" && stop) {
      const stopper = lookup.user(stop.by);
      return t(stop.handover ? "issues.agent.stoppedLeft" : "issues.agent.stoppedBy", {
        name: stopper ? personName(stopper) : t("common.unknownUser"),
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
    <>
      <Notice
        icon={<Bot aria-hidden="true" />}
        text={
          <>
            <p>{text()}</p>
            {waitText && (
              <p className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-muted-foreground wrap-anywhere">
                <span>{waitText}</span>
                {job && <WaitCauseAction job={job} slug={slug} projectKey={project.key} />}
              </p>
            )}
            {issue.default_red_checks && (
              <p className="text-muted-foreground text-xs wrap-anywhere">
                {t("agents.run.defaultBranchRed", { checks: issue.default_red_checks })}
              </p>
            )}
            {job?.runner_away &&
              job.wait_cause !== "runner_paused" &&
              job.wait_cause !== "runner_away" &&
              (job.state === "running" || job.state === "queued") && (
                <p className="text-[var(--tag-amber)]">
                  {t(
                    job.state === "queued"
                      ? "agents.run.runnerAwayQueued"
                      : "agents.run.runnerAway",
                  )}
                </p>
              )}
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
            {paused && (
              <p>
                {isOwner ? t("issues.agent.pausedByYou") : t("issues.agent.pausedBy", { owner })}
              </p>
            )}
          </>
        }
      >
        {job?.wait_cause === "leak" && canManage && (
          <Button variant="outline" size="sm" onClick={() => setAllowPathOpen(true)}>
            {t("agents.run.wait.allowPath")}
          </Button>
        )}
        {job?.wait_cause === "repo" && writable && (
          <Button variant="outline" size="sm" onClick={() => setChooseRepoOpen(true)}>
            {t("agents.run.wait.chooseRepo")}
          </Button>
        )}
        {canFreshRetry && job && (
          <Button
            variant="outline"
            size="sm"
            pending={retry.isPending}
            onClick={() => setFreshOpen(true)}
          >
            {t("agents.composer.retryFresh")}
          </Button>
        )}
        {job && writable && (
          <Button asChild variant="outline" size="sm">
            <Link
              to="/w/$slug/p/$projectKey/agents"
              params={{ slug, projectKey: project.key }}
              search={{
                agent: job.agent_id ?? undefined,
                tab: "runs",
                job: job.id,
              }}
            >
              {t("agents.run.jobLink")}
            </Link>
          </Button>
        )}
        {paused && isOwner && (
          <Button asChild variant="outline" size="sm">
            <Link to="/settings/w/$slug/agents" params={{ slug }}>
              {t("settings.agents.open")}
            </Link>
          </Button>
        )}
        {state && (state === "needs_approval" ? isOwner : writable) && (
          <AgentActions issueId={issue.id} state={state} paused={paused} />
        )}
      </Notice>
      {job && (
        <FreshRetryDialog
          open={freshOpen}
          onOpenChange={setFreshOpen}
          issueKey={issue.key}
          onConfirm={() => retry.mutateAsync({ id: job.id, fresh: true })}
        />
      )}
      <AllowPathDialog
        open={allowPathOpen}
        onOpenChange={setAllowPathOpen}
        projectId={project.id}
      />
      {chooseRepoOpen && (
        <ChooseRepoDialog
          open
          onOpenChange={setChooseRepoOpen}
          projectId={project.id}
          issueId={issue.id}
          currentRepoId={issue.repo_id}
          currentRepoNone={issue.repo_none}
        />
      )}
    </>
  );
}
