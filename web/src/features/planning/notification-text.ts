import type { HistoryEvent } from "@/api/types";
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
};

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
