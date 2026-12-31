import type { Reminded } from "@/api/reminders";
import type {
  AutoUpdateNotice,
  BackupNotice,
  GitNotice,
  Notification,
  ReportNotice,
  RunnerNotice,
  VersionNotice,
} from "@/api/types";
import { agentLimitLabel, programDisplayName } from "@/features/agents/status";
import { type MessageKey, t, translateDetail } from "@/i18n";
import { formatBytes, formatClockTime, formatCompact, formatDay, toDay } from "@/lib/format";

const byKind: Record<string, MessageKey> = {
  "comment.created": "planning.inbox.commented",
  mentioned: "planning.inbox.mentioned",
  "issue.due": "planning.inbox.due",
  "issue.overdue": "planning.inbox.overdue",
  "issue.resolved": "planning.inbox.resolved",
  "issue.reopened": "planning.inbox.reopened",
  "agent.assigned": "planning.inbox.assigned",
  "agent.approval_needed": "planning.inbox.approval",
  "agent.quiet": "planning.inbox.quiet",
  "agent.unpushed_after_merge": "planning.inbox.unpushedAfterMerge",
  "agent.asked": "planning.inbox.asked",
  "agent.answered": "planning.inbox.questionAnswered",
  "agent.withdrew": "planning.inbox.questionWithdrawn",
  "agent.passed_question": "planning.inbox.asked",
  "agent.passed_plan": "planning.inbox.planned",
  "agent.messaged": "planning.inbox.agentMessaged",
  "agent.message_undelivered": "planning.inbox.agentMessageUndelivered",
  "agent.comment_unread": "planning.inbox.commentUnread",
  "question.answered": "planning.inbox.questionAnswered",
  "question.corrected": "planning.inbox.questionCorrected",
  "question.plan_decided": "planning.inbox.questionPlanDecided",
  "question.asked_back": "planning.inbox.questionAskedBack",
  "question.noted": "planning.inbox.questionNoted",
  "question.closed": "planning.inbox.questionClosed",
  "issue.children_done": "planning.inbox.childrenDone",
  "issue.planned": "planning.inbox.createdMany",
  "release.tag_announced": "planning.inbox.releaseTagAnnounced",
  "release.tag_stopped": "planning.inbox.releaseTagStopped",
  "release.tag_cancelled": "planning.inbox.releaseTagCancelled",
  "release.tag_workflow_blocked": "planning.inbox.releaseTagWorkflowBlocked",
  "release.tag_run_failed": "planning.inbox.releaseTagRunFailed",
  "release.tag_refused": "planning.inbox.releaseTagRefused",
};

const gitTitles: Record<string, MessageKey> = {
  "git.expires": "planning.inbox.gitExpires",
  "git.expired": "planning.inbox.gitExpired",
  "git.no_access": "planning.inbox.gitNoAccess",
  "git.paused": "planning.inbox.gitPaused",
  "git.events": "planning.inbox.gitEvents",
};

const runnerTitles: Record<string, MessageKey> = {
  "runner.signed_out": "planning.inbox.runnerSignedOut",
  "runner.away": "planning.inbox.runnerAway",
  "runner.disk_low": "planning.inbox.runnerDiskLow",
  "runner.unpushed": "planning.inbox.runnerUnpushed",
  "runner.brain_pending": "planning.inbox.runnerBrainPending",
  "runner.limit_reached": "planning.inbox.runnerLimitReached",
};

const reportTitles: Record<string, MessageKey> = {
  "report.taken_up": "planning.inbox.reportTakenUp",
  "report.question": "planning.inbox.reportQuestion",
  "report.declined": "planning.inbox.reportDeclined",
  "report.reopened": "planning.inbox.reportReopened",
  "report.released": "planning.inbox.reportReleased",
};

const runnerUnpushedReasons: Record<string, MessageKey> = {
  "uncommitted changes": "planning.inbox.runnerUnpushedUncommitted",
  "unpushed commits": "planning.inbox.runnerUnpushedCommits",
  "local changes": "agents.runners.unpushedLocal",
};

function unpushedReasonText(reason: string | undefined): string | undefined {
  const trimmed = reason?.trim();
  if (!trimmed) return undefined;
  const normalized = trimmed.toLowerCase();
  const key = Object.hasOwn(runnerUnpushedReasons, normalized)
    ? runnerUnpushedReasons[normalized]
    : undefined;
  return key ? t(key as "agents.runners.unpushedLocal") : trimmed;
}

/** The notice about a GitHub account, or undefined for one about backups, runners, or reports. */
export function gitNotice(item: Notification): GitNotice | undefined {
  const { details } = item;
  if (item.event.kind.startsWith("runner.") || item.event.kind.startsWith("report.")) {
    return undefined;
  }
  return details && "workspace_id" in details ? details : undefined;
}

/** The notice about a runner or a non-issue brain change, or undefined for other notices. */
export function runnerNotice(item: Notification): RunnerNotice | undefined {
  const { details } = item;
  if (!item.event.kind.startsWith("runner.") || !details) return undefined;
  if ("place" in details || "version" in details || "workspace_id" in details) return undefined;
  return details;
}

const questionKinds = new Set([
  "agent.asked",
  "agent.answered",
  "agent.withdrew",
  "agent.passed_question",
  "agent.passed_plan",
  "agent.messaged",
  "question.answered",
  "question.corrected",
  "question.plan_decided",
  "question.asked_back",
  "question.noted",
  "question.closed",
]);

const autoUpdateTitles: Record<string, MessageKey> = {
  "autoupdate.installed": "planning.inbox.autoUpdateInstalled",
  "autoupdate.rolled_back": "planning.inbox.autoUpdateRolledBack",
  "autoupdate.failed": "planning.inbox.autoUpdateFailed",
  "autoupdate.bad_signature": "planning.inbox.autoUpdateBadSig",
  "autoupdate.overdue": "planning.inbox.autoUpdateOverdue",
};

/** The title of the issue, page or project, or of a notice about the installation. */
export function notificationTitle(item: Notification): string {
  const kind = item.event.kind;
  if (kind === "backup.failed") return t("planning.inbox.backupFailed");
  if (kind === "backup.good") return t("planning.inbox.backupGood");
  if (kind === "version.security") return t("planning.inbox.versionSecurity");
  if (!item.title && kind.startsWith("automation.")) return t("planning.inbox.automationTitle");
  const auto = Object.hasOwn(autoUpdateTitles, kind) ? autoUpdateTitles[kind] : undefined;
  if (auto) return t(auto as "planning.inbox.autoUpdateInstalled");
  const git = Object.hasOwn(gitTitles, kind) ? gitTitles[kind] : undefined;
  if (git) return t(git as "planning.inbox.gitExpired");
  const runner = Object.hasOwn(runnerTitles, kind) ? runnerTitles[kind] : undefined;
  if (runner) return t(runner as "planning.inbox.runnerAway");
  const report = Object.hasOwn(reportTitles, kind) ? reportTitles[kind] : undefined;
  if (report) return t(report as "planning.inbox.reportTakenUp");
  if (!item.title && questionKinds.has(kind)) return t("planning.inbox.questionTitle");
  return item.title || "";
}

/** What a notice of the server is about. */
export function noticeText(
  details:
    | BackupNotice
    | GitNotice
    | VersionNotice
    | RunnerNotice
    | AutoUpdateNotice
    | ReportNotice,
  kind?: string,
): string {
  if (kind?.startsWith("autoupdate.")) {
    if ("version" in details) {
      return [details.version, "detail" in details ? details.detail : undefined]
        .filter(Boolean)
        .join(" · ");
    }
    return "";
  }
  if (kind?.startsWith("runner.")) {
    return "place" in details || "version" in details || "workspace_id" in details
      ? ""
      : runnerText(details, kind);
  }
  if (kind?.startsWith("report.")) {
    return "code" in details ? reportText(details) : "";
  }
  if ("place" in details) return backupText(details);
  if ("code" in details) return reportText(details);
  if ("version" in details) {
    return t("planning.inbox.versionOut", { version: details.version });
  }
  if (!("workspace_id" in details)) return runnerText(details, kind);
  const { name, workspace, expires_at: end, missing_events: missingEvents } = details;
  const when =
    end &&
    end > Date.now() &&
    t("planning.inbox.gitEnds", { date: formatDay(toDay(new Date(end))) });
  const events =
    missingEvents &&
    missingEvents.length > 0 &&
    t("planning.inbox.gitMissingEvents", { events: missingEvents.join(", ") });
  return [name, events, when, workspace].filter(Boolean).join(" · ");
}

/** What a notice about one of the caller's own reports says. */
function reportText({ code, title, reason, version }: ReportNotice): string {
  const trimmedVersion = version?.trim();
  const trimmedReason = reason?.trim();
  const released = trimmedVersion
    ? t("common.report.state.released", { version: trimmedVersion })
    : undefined;
  const why = trimmedReason ? t("common.report.reason", { reason: trimmedReason }) : undefined;
  return [code, title, released, why].filter(Boolean).join(" · ");
}

/** What is wrong with the nightly backups of a place, if anything, and which place it is. */
function backupText({ place, name, problem, error }: BackupNotice): string {
  const where = t(place === "s3" ? "planning.inbox.backupBucket" : "planning.inbox.backupFolder", {
    name,
  });
  const what = problem && t(`planning.inbox.backup.${problem}`);
  return [what, where, error].filter(Boolean).join(" · ");
}

/** What a notice about a runner or a non-issue brain change is about. */
function runnerText(details: RunnerNotice, kind?: string): string {
  const { runner, program, detail, jobs, issue_key: issueKey, reason, bytes, title } = details;
  if (kind === "runner.signed_out") {
    const programLabel = program ? programDisplayName(program) : undefined;
    const where =
      programLabel && runner
        ? t("planning.inbox.runnerProgramOn", { program: programLabel, runner })
        : (programLabel ?? runner);
    const extra =
      detail && detail !== `Waiting: ${program} is signed out on this runner` ? detail : undefined;
    return [where, extra ?? t("planning.inbox.runnerSignedOutSub")].filter(Boolean).join(" · ");
  }
  if (kind === "runner.away") {
    const open = jobs && jobs > 0 ? t("planning.inbox.runnerAwayJobs", { count: jobs }) : undefined;
    return [runner, open].filter(Boolean).join(" · ");
  }
  if (kind === "runner.disk_low") {
    return [runner, t("planning.inbox.runnerDiskLowSub")].filter(Boolean).join(" · ");
  }
  if (kind === "runner.unpushed") {
    const size = bytes && bytes > 0 ? formatBytes(bytes) : undefined;
    return [runner, issueKey, unpushedReasonText(reason), size].filter(Boolean).join(" · ");
  }
  if (kind === "runner.brain_pending") {
    return title || t("planning.inbox.runnerBrainSub");
  }
  if (kind === "runner.limit_reached") {
    const { agent, cause, used, allowed, resume_at: resumeAt, waiting } = details;
    const quota =
      used !== undefined && allowed !== undefined
        ? `${formatCompact(used)}/${formatCompact(allowed)}`
        : undefined;
    const resumes =
      resumeAt && resumeAt > 0
        ? t("agents.state.limit.resumes", { time: formatClockTime(resumeAt) })
        : undefined;
    const queued =
      waiting && waiting > 0 ? t("agents.state.limit.waiting", { count: waiting }) : undefined;
    return [agent, cause ? agentLimitLabel(cause) : undefined, quota, resumes, queued]
      .filter(Boolean)
      .join(" · ");
  }
  const programLabel = program ? programDisplayName(program) : undefined;
  const open = jobs && jobs > 0 ? t("planning.inbox.runnerAwayJobs", { count: jobs }) : undefined;
  const size = bytes && bytes > 0 ? formatBytes(bytes) : undefined;
  return [runner, programLabel, issueKey, title, open, unpushedReasonText(reason), size, detail]
    .filter(Boolean)
    .join(" · ");
}

/** The issue or page behind a notification. Without one there is nothing to be reminded of. */
export function subjectOf({ event, details }: Notification): Reminded | undefined {
  if (details) return;
  if (event.issue_id) return { kind: "issue", id: event.issue_id };
  if (event.page_id) return { kind: "page", id: event.page_id };
}

/** The time to show. A reminder that was held up counts from when it was meant to come. */
export function noticeTime({ event, created_at }: Notification): number {
  return event.kind === "reminder" ? event.created_at : created_at;
}

/** What happened, in a few words. */
export function notificationText({ event, note }: Notification): string {
  if (event.kind === "reminder") {
    return note ? t("planning.inbox.reminderNote", { note }) : t("planning.inbox.reminder");
  }
  if (event.kind === "agent.asked" && event.old_value === "plan")
    return t("planning.inbox.planned");
  if (event.kind === "agent.answered" && event.field === "ask_back") {
    return t("planning.inbox.questionAskedBack");
  }
  if (event.kind === "question.answered" && event.field === "report_sender") {
    return t("planning.inbox.reportQuestionAnswered");
  }
  if (event.kind === "agent.answered" || event.kind === "question.plan_decided") {
    const decision = event.old_value || event.new_value;
    if (decision === "approved") return t("planning.inbox.planApproved");
    if (decision === "sent_back") return t("planning.inbox.planSentBack");
  }
  if (event.kind === "repository.moved") {
    return t("planning.inbox.moved", { count: Number(event.new_value) });
  }
  if (event.kind === "issue.merge_refused") {
    return t(
      event.field === "move" ? "planning.inbox.pullMoveRefused" : "planning.inbox.mergeRefused",
    );
  }
  if (event.kind === "agent.quiet" && event.issue_id === null && event.old_value) {
    return t("planning.inbox.quietMany", { count: Number(event.old_value) });
  }
  switch (event.kind) {
    case "automation.created":
      return t("planning.inbox.automationCreated", { name: event.new_value ?? "" });
    case "automation.changed":
      return t("planning.inbox.automationChanged", { name: event.new_value ?? "" });
    case "automation.on":
      return t("planning.inbox.automationOn", { name: event.new_value ?? "" });
    case "automation.off":
      return t("planning.inbox.automationOff", { name: event.new_value ?? "" });
    case "automation.stopped":
      return t("planning.inbox.automationStopped", {
        name: event.old_value ?? "",
        reason: translateDetail(event.new_value ?? "") ?? event.new_value ?? "",
      });
    case "automation.notice":
      return t("planning.inbox.automationNotice", {
        name: event.old_value ?? "",
        text: event.new_value ?? "",
      });
  }
  const key =
    (Object.hasOwn(byKind, event.kind) ? byKind[event.kind] : undefined) ??
    (event.field === "assignee_id"
      ? "planning.inbox.assigned"
      : event.field === "status_id"
        ? "planning.inbox.status"
        : "planning.inbox.updated");
  // None of these messages takes variables, which the general key type cannot tell.
  return t(key as "planning.inbox.updated");
}
