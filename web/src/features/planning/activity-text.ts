import { useFindUser } from "@/api/members";
import type { ActivityEntry, Priority } from "@/api/types";
import { findAgentProgram } from "@/components/agent-programs";
import { t, translateDetail } from "@/i18n";
import { formatDay } from "@/lib/format";
import { personName } from "@/lib/person";

const priorities: Priority[] = ["none", "low", "medium", "high", "urgent"];

/** What happened, with the names behind its values where the server gives them. */
type Happened = Pick<ActivityEntry, "event" | "old_name" | "new_name">;

/** Turns what happened to an issue or page into a sentence that starts with who did it. */
export function useActivityText(workspaceId: string): (entry: Happened) => string {
  const findUser = useFindUser(workspaceId);
  const person = (id: string | null) => {
    const found = findUser(id);
    return found ? personName(found) : t("common.unknownUser");
  };

  const change = (entry: Happened, actor: string): string => {
    const { event, old_name: from, new_name: to } = entry;
    const { field, old_value: before, new_value: after } = event;
    const page = event.page_id !== null;
    switch (field) {
      case "title":
        return t("planning.activity.title", { actor });
      case "description":
        return t("planning.activity.description", { actor });
      case "body":
        return t("planning.activity.body", { actor });
      // The names are missing once a status or type is deleted.
      case "status_id":
        return from && to
          ? t("planning.activity.statusFrom", { actor, from, to })
          : t("planning.activity.status", { actor });
      case "type_id":
        return from && to
          ? t("planning.activity.typeFrom", { actor, from, to })
          : t("planning.activity.type", { actor });
      case "priority": {
        const priority = priorities.find((item) => item === after) ?? "none";
        return t("planning.activity.priority", { actor, value: t(`common.priority.${priority}`) });
      }
      case "assignee_id":
        return after
          ? t("planning.activity.assigned", { actor, name: person(after) })
          : t("planning.activity.unassigned", { actor });
      case "start_date":
        return after
          ? t("planning.activity.start", { actor, date: formatDay(after) })
          : t("planning.activity.noStart", { actor });
      case "due_date":
        return after
          ? t("planning.activity.due", { actor, date: formatDay(after) })
          : t("planning.activity.noDue", { actor });
      case "label_ids":
        return t("planning.activity.labels", { actor });
      case "sprint_id":
        if (after) {
          return to
            ? t("planning.activity.sprintTo", { actor, name: to })
            : t("planning.activity.sprint", { actor });
        }
        return from
          ? t("planning.activity.sprintFrom", { actor, name: from })
          : t("planning.activity.noSprint", { actor });
      case "release_ids":
        return t("planning.activity.releases", { actor });
      case "estimate":
        return t("planning.activity.estimate", { actor });
      case "recurrence":
      case "recurrence_day":
        return t("planning.activity.recurrence", { actor });
      case "parent_id":
        return t(page ? "planning.activity.pageMoved" : "planning.activity.parent", { actor });
      case "project_id":
        return t("planning.activity.project", { actor });
      case "space_id":
        return t("planning.activity.space", { actor });
      case "links":
        return t(after ? "planning.activity.linked" : "planning.activity.unlinked", { actor });
      case "urls":
        return t("planning.activity.urls", { actor });
      case "pull_opened":
        return t("planning.activity.pullOpened", { actor });
      case "pull_merged":
        return t("planning.activity.pullMerged", { actor });
      case "github_closed":
        return t("planning.activity.githubClosed", { actor });
      case "github_follows":
        return t("planning.activity.githubLeft", { actor });
      case "files":
        return after
          ? t("planning.activity.fileAdded", { actor, name: after })
          : t("planning.activity.fileDeleted", { actor, name: before ?? "" });
      case "handover":
        return t("planning.activity.handover", { actor });
      case "done_reason":
        return t("planning.activity.doneReason", { actor });
      case "archived_at":
        return t(after ? "planning.activity.archived" : "planning.activity.unarchived", { actor });
      case "icon":
        return t("planning.activity.icon", { actor });
      case "state":
        return t(after === "draft" ? "planning.activity.draft" : "planning.activity.published", {
          actor,
        });
      case "confirmed":
        return t(after ? "planning.activity.confirmed" : "planning.activity.unconfirmed", {
          actor,
        });
      case "replaced_by":
        return t(after ? "planning.activity.replaced" : "planning.activity.notReplaced", {
          actor,
        });
      case "revision":
        return t("planning.activity.revision", { actor, number: after ?? "" });
      default:
        return field.startsWith("field:")
          ? t("planning.activity.field", { actor })
          : t("planning.activity.changed", { actor });
    }
  };

  return (entry) => {
    const { event } = entry;
    const actor = event.automation
      ? t("planning.activity.automation", { name: event.automation })
      : event.via === "system"
        ? "Kura"
        : person(event.actor_id);
    const page = event.page_id !== null;
    const isPlan = event.old_value === "plan";
    switch (event.kind) {
      case "issue.created":
      case "page.created":
        return t(page ? "planning.activity.pageCreated" : "planning.activity.issueCreated", {
          actor,
        });
      case "issue.deleted":
      case "page.deleted":
        return t("planning.activity.trashed", { actor });
      case "issue.restored":
      case "page.restored":
        return t("planning.activity.restored", { actor });
      case "issue.updated":
      case "page.updated":
        return change(entry, actor);
      case "issue.resolved":
        return t("planning.activity.resolved", { actor });
      case "issue.reopened":
        return t("planning.activity.reopened", { actor });
      case "issue.due":
        return t("planning.activity.isDue");
      case "issue.overdue":
        return t("planning.activity.isOverdue");
      case "comment.created":
        return t("planning.activity.commented", { actor });
      case "comment.updated":
        if (event.field !== "resolved") return t("planning.activity.commentEdited", { actor });
        return t(
          event.new_value === "true"
            ? "planning.activity.threadResolved"
            : "planning.activity.threadReopened",
          { actor },
        );
      case "comment.deleted":
        return t("planning.activity.commentDeleted", { actor });
      case "mentioned":
        return t("planning.activity.mentioned", { actor });
      case "agent.assigned":
        return event.new_value
          ? t("planning.activity.assigned", { actor, name: person(event.new_value) })
          : t("planning.activity.agentStarted", { actor });
      case "agent.approval_needed":
        return t("planning.activity.approval", { name: person(event.new_value) });
      case "agent.quiet":
        return event.issue_id === null && event.old_value
          ? t("planning.activity.quietMany", {
              name: person(event.new_value),
              count: Number(event.old_value),
            })
          : t("planning.activity.quiet", { name: person(event.new_value) });
      case "agent.program_changed": {
        const formatProg = (raw: string | null) => {
          if (!raw) return "";
          const paren = raw.indexOf(" (");
          if (paren === -1) return findAgentProgram(raw)?.label ?? raw;
          const base = raw.slice(0, paren);
          return `${findAgentProgram(base)?.label ?? base}${raw.slice(paren)}`;
        };
        const from = formatProg(event.old_value);
        const to = formatProg(event.new_value);
        if (event.field === "limit")
          return t("planning.activity.programChangedLimit", { from, to });
        if (event.field === "signed_out")
          return t("planning.activity.programChangedSignedOut", { from, to });
        return t("planning.activity.programChanged", { from, to });
      }
      case "agent.asked":
        return t(isPlan ? "planning.activity.planned" : "planning.activity.asked", { actor });
      case "report.question_asked":
        return t("planning.activity.reportQuestionAsked", { actor });
      case "agent.answered":
        if (event.old_value === "approved") return t("planning.activity.planApproved", { actor });
        if (event.old_value === "sent_back") return t("planning.activity.planSentBack", { actor });
        return t("planning.activity.answered", { actor });
      case "agent.withdrew":
        return t(isPlan ? "planning.activity.planWithdrew" : "planning.activity.withdrew", {
          actor,
        });
      case "agent.stopped":
        return t("planning.activity.agentStopped", { actor, name: person(event.new_value) });
      case "issue.children_done":
        return t("planning.activity.childrenDone");
      case "issue.branch_deleted":
        return t("planning.activity.branchDeleted", { actor, name: event.old_value ?? "" });
      case "issue.planned":
        return t("planning.activity.createdMany", { actor, count: Number(event.new_value) });
      case "issue.merge_refused":
        return t(
          event.field === "move"
            ? "planning.activity.pullMoveRefused"
            : "planning.activity.mergeRefused",
          { actor },
        );
      case "issue.pull_outside_commit":
        return t("planning.activity.pullOutsideCommit", {
          actor,
          commit: (event.old_value ?? "").slice(0, 7),
        });
      case "release.tag_announced":
        return t("planning.activity.releaseTagAnnounced", {
          actor,
          tag: event.new_value ?? "",
        });
      case "release.tag_stopped":
        return t("planning.activity.releaseTagStopped", {
          actor,
          tag: event.old_value ?? "",
        });
      case "release.tag_now":
        return t("planning.activity.releaseTagNow", {
          actor,
          tag: event.new_value ?? "",
        });
      case "release.tag_cancelled":
        return t("planning.activity.releaseTagCancelled", {
          tag: event.old_value ?? "",
        });
      case "release.tagged":
        return t("planning.activity.releaseTagged", {
          tag: event.new_value ?? "",
        });
      case "release.tag_workflow_blocked":
        return t("planning.activity.releaseTagWorkflowBlocked", {
          tag: event.old_value ?? "",
        });
      case "release.tag_refused":
        return t("planning.activity.releaseTagRefused", {
          tag: event.old_value ?? "",
        });
      case "release.tag_run_failed":
        return t("planning.activity.releaseTagRunFailed", {
          tag: event.old_value ?? "",
        });
      case "automation.created":
        return t("planning.activity.automationCreated", {
          actor,
          name: event.new_value ?? "",
        });
      case "automation.changed":
        return t("planning.activity.automationChanged", {
          actor,
          name: event.new_value ?? "",
        });
      case "automation.on":
        return t("planning.activity.automationOn", {
          actor,
          name: event.new_value ?? "",
        });
      case "automation.off":
        return t("planning.activity.automationOff", {
          actor,
          name: event.new_value ?? "",
        });
      case "automation.stopped":
        return t("planning.activity.automationStopped", {
          name: event.old_value ?? "",
          reason: translateDetail(event.new_value ?? "") ?? event.new_value ?? "",
        });
      case "automation.notice":
        return t("planning.activity.automationNotice", {
          name: event.old_value ?? "",
          text: event.new_value ?? "",
        });
      case "agent.removed":
        return t("planning.activity.agentRemoved", { name: person(event.old_value) });
      default:
        return t("planning.activity.changed", { actor });
    }
  };
}
