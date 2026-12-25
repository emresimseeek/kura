import { type ReactNode, useMemo } from "react";
import type { Issue, Project, ProjectDetail, Sprint, StatusCategory } from "@/api/types";
import { IssueTypeIcon, PriorityIcon, StatusIcon } from "@/components/issue-icons";
import { ProjectIcon } from "@/components/project-icon";
import { UserAvatar } from "@/components/user-avatar";
import { t } from "@/i18n";
import { parseDay, toDay } from "@/lib/format";
import { personName } from "@/lib/person";
import { priorities } from "./filters";
import type { Lookup } from "./lookup";

export type GroupBy =
  | "none"
  | "status"
  | "category"
  | "assignee"
  | "priority"
  | "type"
  | "epic"
  | "sprint"
  | "project"
  | "due";

export interface IssueGroup {
  /** The value that its issues share. "" for those without one. */
  id: string;
  title: string;
  icon?: ReactNode;
  items: Issue[];
  /** Set when the group is an epic, which then is no item of any group. */
  epic?: Issue;
}

interface GroupSources {
  /** Names the groups by project at once, before the details that the lookup waits for. */
  projects?: Project[];
  /** Gives statuses and types their order. */
  project?: ProjectDetail;
  epics?: Issue[];
  sprints?: Sprint[];
  /** Issues that are not in the list but above some of it. */
  parents?: Issue[];
}

type Head = Omit<IssueGroup, "items">;

/** Finds the epic above an issue, also above the parent of a subtask. */
function epicFinder(issues: Issue[], epics: Issue[], above: Issue[]): (issue: Issue) => string {
  const epicIds = new Set(epics.map((epic) => epic.id));
  const parents = new Map([...above, ...issues].map((issue) => [issue.id, issue.parent_id]));
  return (issue) => {
    const parent = issue.parent_id;
    if (!parent) return "";
    if (epicIds.has(parent)) return parent;
    const above = parents.get(parent);
    return above && epicIds.has(above) ? above : "";
  };
}

const categoryOrder: readonly StatusCategory[] = ["in_progress", "todo", "backlog", "done"];
const dueOrder = ["overdue", "today", "week", "later", "none"] as const;

function dueGroup(issue: Issue, lookup: Lookup): (typeof dueOrder)[number] {
  if (!issue.due_date) return "none";
  if (lookup.isOverdue(issue)) return "overdue";
  if (issue.due_date <= lookup.today) return "today";
  const week = parseDay(lookup.today);
  week.setDate(week.getDate() + 7);
  return issue.due_date <= toDay(week) ? "week" : "later";
}

/** How to put issues into groups: the group of an issue, and the groups in order. */
function plan(
  by: GroupBy,
  issues: Issue[],
  lookup: Lookup,
  { projects, project, epics = [], sprints = [], parents = [] }: GroupSources,
): { keyOf: (issue: Issue) => string; heads: Head[] } {
  switch (by) {
    case "none":
      return { keyOf: () => "", heads: [{ id: "", title: "" }] };
    case "status":
      return {
        keyOf: (issue) => issue.status_id,
        heads: (project?.statuses ?? []).map((status) => ({
          id: status.id,
          title: status.name,
          icon: <StatusIcon status={status} decorative />,
        })),
      };
    case "category":
      return {
        keyOf: (issue) => lookup.status(issue)?.category ?? "todo",
        heads: categoryOrder.map((id) => ({ id, title: t(`common.category.${id}`) })),
      };
    case "type":
      return {
        keyOf: (issue) => issue.type_id,
        heads: (project?.types ?? []).map((type) => ({
          id: type.id,
          title: type.name,
          icon: <IssueTypeIcon type={type} decorative />,
        })),
      };
    case "priority":
      return {
        keyOf: (issue) => issue.priority,
        heads: priorities.map((id) => ({
          id,
          title: t(`common.priority.${id}`),
          icon: <PriorityIcon priority={id} decorative />,
        })),
      };
    case "due":
      return {
        keyOf: (issue) => dueGroup(issue, lookup),
        heads: dueOrder.map((id) => ({ id, title: t(`issues.due.${id}`) })),
      };
    case "assignee": {
      const people = [...new Set(issues.map((issue) => issue.assignee_id))]
        .filter((id) => id !== null)
        .map((id) => ({ id, user: lookup.user(id) }))
        .map(({ id, user }) => ({
          id,
          title: user ? personName(user) : t("common.unknownUser"),
          icon: <UserAvatar user={user} size="sm" decorative />,
        }))
        .sort((a, b) => a.title.localeCompare(b.title));
      const nobody = {
        id: "",
        title: t("common.userPicker.unassigned"),
        icon: <UserAvatar user={null} size="sm" decorative />,
      };
      return { keyOf: (issue) => issue.assignee_id ?? "", heads: [...people, nobody] };
    }
    case "epic":
      return {
        keyOf: epicFinder(issues, epics, parents),
        heads: [
          ...epics.map((epic) => ({ id: epic.id, title: `${epic.key} ${epic.title}`, epic })),
          { id: "", title: t("issues.none.epic") },
        ],
      };
    case "sprint": {
      const known = new Set(sprints.map((sprint) => sprint.id));
      return {
        keyOf: (issue) => (issue.sprint_id && known.has(issue.sprint_id) ? issue.sprint_id : ""),
        heads: [
          ...sprints.map((sprint) => ({ id: sprint.id, title: sprint.name })),
          { id: "", title: t("issues.none.sprint") },
        ],
      };
    }
    case "project": {
      const known = new Map(projects?.map((item) => [item.id, item]));
      const owners = new Map<string, Project>();
      for (const issue of issues) {
        const owner = known.get(issue.project_id) ?? lookup.project(issue);
        if (owner) owners.set(owner.id, owner);
      }
      return {
        keyOf: (issue) => (owners.has(issue.project_id) ? issue.project_id : ""),
        heads: [
          ...[...owners.values()]
            // As in the sidebar. Ranks are compared byte by byte.
            .sort((a, b) => (a.rank < b.rank ? -1 : 1))
            .map((item) => ({
              id: item.id,
              title: item.name,
              icon: <ProjectIcon project={item} />,
            })),
          { id: "", title: t("common.loading") },
        ],
      };
    }
  }
}

/** Groups issues and keeps their order. Groups without issues are left out. */
export function useGroups(
  issues: Issue[],
  by: GroupBy,
  lookup: Lookup,
  { projects, project, epics, sprints, parents }: GroupSources = {},
): IssueGroup[] {
  return useMemo(() => {
    const { keyOf, heads } = plan(by, issues, lookup, {
      projects,
      project,
      epics,
      sprints,
      parents,
    });
    const shown = new Set(issues.map((issue) => issue.id));
    const headEpics = new Set(heads.map((head) => head.epic?.id));
    const items = new Map<string, Issue[]>();
    for (const issue of issues) {
      if (headEpics.has(issue.id)) continue;
      const key = keyOf(issue);
      const group = items.get(key);
      if (group) group.push(issue);
      else items.set(key, [issue]);
    }
    return heads
      .map((head) => ({ ...head, items: items.get(head.id) ?? [] }))
      .filter(
        (group) =>
          by === "none" || group.items.length > 0 || (group.epic && shown.has(group.epic.id)),
      );
  }, [issues, by, lookup, projects, project, epics, sprints, parents]);
}
