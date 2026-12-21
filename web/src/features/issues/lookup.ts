import { useQueries } from "@tanstack/react-query";
import { useMemo } from "react";
import { useLabels } from "@/api/labels";
import { useFindUser } from "@/api/members";
import { canWriteProject, projectQuery } from "@/api/projects";
import type { Issue, IssueType, Label, Person, ProjectDetail, Sprint, Status } from "@/api/types";
import { useToday } from "@/hooks/use-today";

/** Turns the IDs on an issue into what they stand for. Undefined while loading, or when deleted. */
export interface Lookup {
  workspaceId: string;
  /** YYYY-MM-DD in the time zone of the person. */
  today: string;
  project: (issue: Issue) => ProjectDetail | undefined;
  status: (issue: Issue) => Status | undefined;
  type: (issue: Issue) => IssueType | undefined;
  labels: (issue: Pick<Issue, "label_ids">) => Label[];
  user: (id: string | null) => Person | undefined;
  /** Only on screens that pass them to useLookup. */
  sprint: (issue: Issue) => Sprint | undefined;
  parent: (issue: Issue) => Issue | undefined;
  canWrite: (issue: Issue) => boolean;
  isOverdue: (issue: Pick<Issue, "due_date" | "resolved_at">) => boolean;
}

function byId<T extends { id: string }>(items: T[] = []): Map<string, T> {
  return new Map(items.map((item) => [item.id, item]));
}

/** Stays the same object until something in it changes, so memoized cards and rows stay put. */
export function useLookup(
  workspaceId: string,
  projects: ProjectDetail[],
  { sprints, parents }: { sprints?: Sprint[]; parents?: Issue[] } = {},
): Lookup {
  const { data: labels } = useLabels(workspaceId);
  const user = useFindUser(workspaceId);
  const today = useToday();
  return useMemo(() => {
    const projectsById = byId(projects);
    const statuses = byId(projects.flatMap((project) => project.statuses));
    const types = byId(projects.flatMap((project) => project.types));
    const labelsById = byId(labels);
    const sprintsById = byId(sprints);
    const parentsById = byId(parents);
    return {
      workspaceId,
      today,
      project: (issue) => projectsById.get(issue.project_id),
      status: (issue) => statuses.get(issue.status_id),
      type: (issue) => types.get(issue.type_id),
      labels: (issue) =>
        issue.label_ids
          .map((id) => labelsById.get(id))
          .filter((label) => label !== undefined)
          .sort((a, b) => a.name.localeCompare(b.name)),
      user,
      sprint: (issue) => (issue.sprint_id ? sprintsById.get(issue.sprint_id) : undefined),
      parent: (issue) => (issue.parent_id ? parentsById.get(issue.parent_id) : undefined),
      canWrite: (issue) => {
        const project = projectsById.get(issue.project_id);
        return project !== undefined && canWriteProject(project) && issue.deleted_at === null;
      },
      isOverdue: (issue) =>
        issue.due_date !== null && issue.resolved_at === null && issue.due_date < today,
    };
  }, [workspaceId, projects, labels, user, today, sprints, parents]);
}

const none: Issue[] = [];

/** The issues that can be the parent of others. Undefined while nothing on screen needs them. */
export function useParents(needed: boolean, ...lists: (Issue[] | undefined)[]) {
  const [first = none, second = none, third = none] = lists;
  return useMemo(
    () => (needed ? [...first, ...second, ...third] : undefined),
    [needed, first, second, third],
  );
}

/** For lists over several projects: loads each project once. */
export function useProjectDetails(ids: string[]): ProjectDetail[] {
  const wanted = [...new Set(ids)].sort();
  return useQueries({
    queries: wanted.map((id) => projectQuery(id)),
    combine: combineProjects,
  });
}

const combineProjects = (results: { data?: ProjectDetail }[]) =>
  results.map((result) => result.data).filter((project) => project !== undefined);

/** Whether the rules of the project let the signed-in person change this status. */
export function canChangeStatus(project: ProjectDetail, from: string, to: string): boolean {
  if (from === to || project.transitions.length === 0) return true;
  return project.transitions.some(
    (rule) =>
      rule.to_status_id === to &&
      (rule.from_status_id === null || rule.from_status_id === from) &&
      (rule.min_role === "member" || project.access === "manage"),
  );
}
