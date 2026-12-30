import { Settings2, Zap } from "lucide-react";
import { useHistory } from "@/api/issues";
import { useLabels } from "@/api/labels";
import { useReleases, useSprints } from "@/api/planning";
import { useProjects } from "@/api/projects";
import type {
  ErrorCode,
  HistoryEvent,
  IssueDetail,
  IssueLinkKind,
  ProjectDetail,
} from "@/api/types";
import { findAgentProgram } from "@/components/agent-programs";
import { ErrorState } from "@/components/error-state";
import { RelativeTime } from "@/components/relative-time";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { t, translateDetail } from "@/i18n";
import { codeMessage } from "@/lib/errors";
import { formatDay, formatNumber } from "@/lib/format";
import { personName } from "@/lib/person";
import { priorities } from "../filters";
import type { Lookup } from "../lookup";
import { repeatText } from "./repeat";

interface HistoryProps {
  issue: IssueDetail;
  project: ProjectDetail;
  lookup: Lookup;
}

export function History({ issue, project, lookup }: HistoryProps) {
  const history = useHistory(issue.id);
  const describe = useDescribe({ issue, project, lookup });

  if (history.isPending) return <ListSkeleton rows={4} />;
  if (history.isError) {
    return (
      <ErrorState error={history.error} onRetry={() => void history.refetch()} className="py-6" />
    );
  }
  return (
    <div className="grid gap-2">
      <ol className="grid gap-2">
        {history.data.pages.flat().map((event) => {
          const text = describe(event);
          if (!text) return null;
          return (
            <li key={event.id} className="flex items-start gap-2">
              {event.automation ? (
                <span className="flex size-5 shrink-0 items-center justify-center text-muted-foreground">
                  <Zap aria-hidden="true" className="size-4" />
                </span>
              ) : event.actor_id ? (
                <UserAvatar user={lookup.user(event.actor_id)} size="sm" decorative />
              ) : (
                <span className="flex size-5 shrink-0 items-center justify-center text-muted-foreground">
                  <Settings2 aria-hidden="true" className="size-4" />
                </span>
              )}
              <p className="min-w-0 flex-1 break-words">
                {text}{" "}
                <RelativeTime
                  value={event.created_at}
                  className="whitespace-nowrap text-muted-foreground text-xs"
                />
              </p>
            </li>
          );
        })}
      </ol>
      {history.hasNextPage && (
        <Button
          variant="ghost"
          size="sm"
          edge="start"
          // The text stands where that of the changes does.
          className="ml-[calc(1.75rem-var(--pull))] w-fit text-muted-foreground"
          pending={history.isFetchingNextPage}
          onClick={() => void history.fetchNextPage()}
        >
          {t("issues.history.more")}
        </Button>
      )}
    </div>
  );
}

const linkKinds: readonly IssueLinkKind[] = [
  "blocks",
  "blocked_by",
  "relates",
  "duplicates",
  "duplicated_by",
];

function parseLinkValue(value: string): { kind?: IssueLinkKind; id: string } {
  const sep = value.indexOf(":");
  if (sep > 0) {
    const kind = value.slice(0, sep);
    if (linkKinds.includes(kind as IssueLinkKind)) {
      return { kind: kind as IssueLinkKind, id: value.slice(sep + 1) };
    }
  }
  return { id: value };
}

const nameOf = (items: { id: string; name: string }[] | undefined, id: string) =>
  items?.find((item) => item.id === id)?.name ?? t("issues.history.deletedValue");

/** Turns an event into a sentence. Null for events that another one already tells. */
function useDescribe({ issue, project, lookup }: HistoryProps) {
  const labels = useLabels(lookup.workspaceId).data;
  const sprints = useSprints(project.id).data;
  const releases = useReleases(project.id).data;
  const projects = useProjects(lookup.workspaceId, { archived: true }).data;
  const related = [issue.parent, ...issue.children, ...issue.links.map((link) => link.issue)];

  const person = (id: string) => {
    const found = lookup.user(id);
    return found ? personName(found) : t("common.unknownUser");
  };
  const issueName = (id: string) =>
    related.find((item) => item?.id === id)?.key ?? t("issues.history.otherIssue");

  const fieldText = (id: string, value: string): string => {
    const field = project.fields.find((item) => item.id === id);
    const parsed = readJson(value);
    if (Array.isArray(parsed)) return parsed.join(", ");
    if (typeof parsed === "boolean") return t(parsed ? "issues.history.on" : "issues.history.off");
    if (typeof parsed === "number") return formatNumber(parsed);
    if (field?.type === "user") return person(String(parsed));
    if (field?.type === "date") return formatDay(String(parsed));
    return String(parsed);
  };

  const valueText = (name: string, value: string): string => {
    if (name.startsWith("field:")) return fieldText(name.slice(6), value);
    switch (name) {
      case "status_id":
        return nameOf(project.statuses, value);
      case "type_id":
        return nameOf(project.types, value);
      case "sprint_id":
        return nameOf(sprints, value);
      case "project_id":
        return nameOf(projects, value);
      case "assignee_id":
        return person(value);
      case "parent_id":
        return issueName(value);
      case "start_date":
      case "due_date":
        return formatDay(value);
      case "recurrence":
        return repeatText(value) ?? value;
      case "priority": {
        const priority = priorities.find((item) => item === value);
        return priority ? t(`common.priority.${priority}`) : value;
      }
      default:
        return value;
    }
  };

  /** Labels and releases are stored as lists, of which only the difference matters. */
  const listText = (
    event: HistoryEvent,
    actor: string,
    kind: "labels" | "releases",
    items: { id: string; name: string }[] | undefined,
  ) => {
    const before = event.old_value?.split(",") ?? [];
    const after = event.new_value?.split(",") ?? [];
    const names = (ids: string[]) => ids.map((id) => nameOf(items, id)).join(", ");
    const added = names(after.filter((id) => !before.includes(id)));
    const removed = names(before.filter((id) => !after.includes(id)));
    if (added && removed) return t(`issues.history.${kind}.changed`, { actor, added, removed });
    if (added) return t(`issues.history.${kind}.added`, { actor, names: added });
    return t(`issues.history.${kind}.removed`, { actor, names: removed });
  };

  const changeText = (event: HistoryEvent, actor: string): string => {
    const { field, old_value: before, new_value: after } = event;
    switch (field) {
      case "description":
        return t("issues.history.description", { actor });
      case "label_ids":
        return listText(event, actor, "labels", labels);
      case "release_ids":
        return listText(event, actor, "releases", releases);
      case "handover":
        return t("issues.history.handover", { actor });
      case "done_reason":
        return t("issues.history.doneReason", { actor, reason: after ?? "" });
      case "archived_at":
        return t(after ? "issues.history.archived" : "issues.history.unarchived", { actor });
      case "links": {
        if (after) {
          return t("issues.history.linked", {
            actor,
            key: event.new_key || t("issues.history.otherIssue"),
          });
        }
        const removed = parseLinkValue(before ?? "");
        const key = event.old_key || t("issues.history.otherIssue");
        return removed.kind
          ? t("issues.history.unlinkedKind", {
              actor,
              kind: t(`issues.links.${removed.kind}`),
              key,
            })
          : t("issues.history.unlinked", { actor, key });
      }
      case "urls":
        if (before && after) return t("issues.history.urlChanged", { actor, url: after });
        return after
          ? t("issues.history.urlAdded", { actor, url: after })
          : t("issues.history.urlRemoved", { actor, url: before ?? "" });
      case "pull_opened":
        return t("issues.history.pullOpened", { actor, url: after ?? "" });
      case "pull_merged":
        return t("issues.history.pullMerged", { actor, url: after ?? "" });
      case "github_closed":
        return t("issues.history.githubClosed", { actor });
      case "github_follows":
        return t("issues.history.githubLeft", { actor });
      case "files":
        return after
          ? t("issues.history.fileAdded", { actor, name: after })
          : t("issues.history.fileDeleted", { actor, name: before ?? "" });
    }
    const what = whatChanged(field, project);
    if (!what) return t("issues.history.changedSomething", { actor });
    const from = before && valueText(field, before);
    const to = after && valueText(field, after);
    if (field === "assignee_id" && to) return t("issues.history.assigned", { actor, name: to });
    if (from && to) return t("issues.history.changed", { actor, what, from, to });
    if (to) return t("issues.history.set", { actor, what, to });
    return t("issues.history.cleared", { actor, what, from: from ?? "" });
  };

  return (event: HistoryEvent): string | null => {
    const actor = actorName(event, person);
    const isPlan = event.old_value === "plan";
    switch (event.kind) {
      case "issue.created":
        return t("issues.history.created", { actor });
      case "issue.updated":
        return changeText(event, actor);
      case "issue.deleted":
        return t("issues.history.trashed", { actor });
      case "issue.restored":
        return t("issues.history.restored", { actor });
      case "comment.updated":
        if (event.field !== "resolved") return t("issues.history.commentEdited", { actor });
        return event.new_value === "true"
          ? t("issues.history.threadResolved", { actor })
          : t("issues.history.threadReopened", { actor });
      case "comment.deleted":
        return t("issues.history.commentDeleted", { actor });
      case "agent.assigned":
        return t("issues.history.agentStarted", { name: person(event.new_value ?? "") });
      case "agent.approval_needed":
        return t("issues.history.agentWaiting", { name: person(event.new_value ?? "") });
      case "agent.quiet":
        return t("issues.history.agentQuiet", { name: person(event.new_value ?? "") });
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
        if (event.field === "limit") return t("issues.history.programChangedLimit", { from, to });
        if (event.field === "signed_out")
          return t("issues.history.programChangedSignedOut", { from, to });
        return t("issues.history.programChanged", { from, to });
      }
      case "agent.asked":
        return t(isPlan ? "issues.history.planned" : "issues.history.agentAsked", { actor });
      case "report.question_asked":
        return t("issues.history.reportQuestionAsked", { actor });
      case "agent.answered":
        if (event.old_value === "approved") return t("issues.history.planApproved", { actor });
        if (event.old_value === "sent_back") return t("issues.history.planSentBack", { actor });
        return t("issues.history.agentAnswered", { actor });
      case "agent.withdrew":
        return t(isPlan ? "issues.history.planWithdrew" : "issues.history.agentWithdrew", {
          actor,
        });
      case "agent.stopped":
        return t("issues.history.agentStopped", { actor, name: person(event.new_value ?? "") });
      case "issue.children_done":
        return event.new_value
          ? t("issues.history.childrenDoneNot", {
              reason: codeMessage(event.new_value as ErrorCode),
            })
          : t("issues.history.childrenDone");
      case "issue.branch_deleted":
        return t("issues.history.branchDeleted", {
          actor,
          branch: event.old_value ?? "",
          commit: event.new_value ?? "",
        });
      case "issue.planned":
        return t("issues.history.createdMany", { actor, count: Number(event.new_value) });
      case "issue.merge_refused": {
        const raw = event.new_value ?? "";
        const reason = translateDetail(raw) ?? raw;
        return t(
          event.field === "move" ? "issues.history.pullMoveRefused" : "issues.history.mergeRefused",
          { actor, reason },
        );
      }
      case "issue.pull_outside_commit": {
        const raw = event.new_value ?? "";
        const reason = translateDetail(raw) ?? raw;
        return t("issues.history.pullOutsideCommit", { actor, reason });
      }
      case "agent.removed":
        return t("issues.history.agentRemoved", { name: person(event.old_value ?? "") });
      default:
        return null;
    }
  };
}

function readJson(value: string): unknown {
  try {
    return JSON.parse(value);
  } catch {
    return value;
  }
}

/** Says who did it, and how when it was not in the browser. */
function actorName(event: HistoryEvent, person: (id: string) => string): string {
  if (event.automation) return t("issues.history.automation", { name: event.automation });
  if (event.via === "system") return "Kura";
  const name = event.actor_id ? person(event.actor_id) : t("common.unknownUser");
  return event.via === "web" ? name : t(`issues.history.through.${event.via}`, { name });
}

/** The part of the sentence that names what changed, or null for a field this version does not know. */
function whatChanged(field: string, project: ProjectDetail): string | null {
  if (field.startsWith("field:")) {
    const name = project.fields.find((item) => item.id === field.slice(6))?.name;
    return t("issues.history.what.field", { name: name ?? t("issues.history.deletedValue") });
  }
  switch (field) {
    case "title":
    case "type_id":
    case "status_id":
    case "priority":
    case "assignee_id":
    case "parent_id":
    case "sprint_id":
    case "project_id":
    case "estimate":
    case "start_date":
    case "due_date":
    case "recurrence":
    case "recurrence_day":
      return t(`issues.history.what.${field}`);
    default:
      return null;
  }
}
