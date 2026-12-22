import type { BackupNotice, HistoryEvent, Notification } from "@/api/types";
import { type MessageKey, t } from "@/i18n";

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
  "agent.asked": "planning.inbox.asked",
};

/** The title of the issue or page, or of a notice about the installation. */
export function notificationTitle(item: Notification): string {
  if (item.event.kind === "backup.failed") return t("planning.inbox.backupFailed");
  if (item.event.kind === "backup.good") return t("planning.inbox.backupGood");
  return item.title;
}

/** What is wrong with the nightly backups of a place, if anything, and which place it is. */
export function noticeText({ place, name, problem, error }: BackupNotice): string {
  const where = t(place === "s3" ? "planning.inbox.backupBucket" : "planning.inbox.backupFolder", {
    name,
  });
  const what = problem && t(`planning.inbox.backup.${problem}`);
  return [what, where, error].filter(Boolean).join(" · ");
}

/** What happened, in a few words. */
export function notificationText(event: HistoryEvent): string {
  const key =
    byKind[event.kind] ??
    (event.field === "assignee_id"
      ? "planning.inbox.assigned"
      : event.field === "status_id"
        ? "planning.inbox.status"
        : "planning.inbox.updated");
  // None of these messages takes variables, which the general key type cannot tell.
  return t(key as "planning.inbox.updated");
}
