import type { IssueQuery, IssueSort, IssueType, Project, Sprint, Status } from "@/api/types";
import { persisted } from "@/lib/persisted";
import { type FilterName, type IssueFilters, withNegation } from "./filter-values";

// What each view of issues asks for. The screens and the router share it, so that what is loaded
// ahead of a click is exactly what the screen shows.

export type Sort = Exclude<IssueSort, "number">;

/** A stored choice, or the first one when nothing valid is stored. */
export function known<T extends string>(value: string, all: readonly T[]): T {
  return all.find((item) => item === value) ?? (all[0] as T);
}

export const projectSorts = ["rank", "priority", "due", "updated", "created", "title"] as const;
export const ownSorts = ["priority", "due", "updated", "created", "title"] as const;

export const boardSort = persisted<string>("board-sort", "rank");
export const listSort = persisted<string>("list-sort", "rank");
export const listDone = persisted("list-done", true);
export const ownSort = persisted<string>("my-issues-sort", "priority");
export const allGroup = persisted<string>("all-issues-group", "project");
export const ownDone = persisted("my-issues-done", false);
export const allSort = persisted<string>("all-issues-sort", "priority");
export const allDone = persisted("all-issues-done", false);
export const timelineDone = persisted("timeline-done", false);

export const listGroupings = [
  "none",
  "status",
  "assignee",
  "priority",
  "type",
  "epic",
  "sprint",
] as const;
export const ownGroupings = ["category", "project", "priority", "due", "none"] as const;
export const boardLanes = ["none", "epic", "assignee", "priority"] as const;
export type LaneBy = (typeof boardLanes)[number];

/** Whether the board had an active sprint last time, by the address of the project. */
export const sprintBefore = persisted<Record<string, boolean>>("board-sprint", {});

export const listGroup = persisted<string>("list-group", "none");
export const listNested = persisted("list-nested", true);
export const allGroupings = ["project", "category", "assignee", "due", "none"] as const;
export const ownGroup = persisted<string>("my-issues-group", "category");
export const boardLaneBy = persisted<string>("board-lanes", "none");

type ProjectOf = Pick<Project, "id" | "sprints_enabled">;

/** The board has its own answer to these filters. */
export function boardWithout(project: ProjectOf): readonly FilterName[] {
  return project.sprints_enabled ? ["sprint_id"] : ["category"];
}

/** The columns of the board. */
export const boardStatuses = (statuses: Status[]) =>
  statuses.filter((status) => status.category !== "backlog");

export function boardQuery(project: ProjectOf, filters: IssueFilters, sort: Sort): IssueQuery {
  return {
    ...filters,
    project_id: project.id,
    ...(sort !== "rank" && { sort }),
    ...(project.sprints_enabled
      ? { sprint_id: ["active"] }
      : { category: ["todo", "in_progress", "done"] }),
  };
}

export function listQuery(
  project: ProjectOf,
  filters: IssueFilters,
  { sort, done, archived = false }: { sort: Sort; done: boolean; archived?: boolean },
): IssueQuery {
  return {
    ...filters,
    project_id: project.id,
    sort,
    ...(done || filters.category || filters.status_id ? {} : { category: ["!done"] }),
    ...(archived ? { archived } : {}),
  };
}

/** The sections of the backlog already say this. */
export const backlogWithout = ["sprint_id", "category"] as const;

/** What waits for a sprint. */
export function waitingQuery(project: ProjectOf, filters: IssueFilters): IssueQuery {
  return {
    ...filters,
    project_id: project.id,
    ...(project.sprints_enabled
      ? { category: ["!done"], sprint_id: ["none"] }
      : { category: ["backlog"] }),
  };
}

/** The sprints that are not closed, the active one first. */
export function openSprints(sprints: Sprint[] | undefined): Sprint[] {
  const open = (sprints ?? []).filter((sprint) => sprint.state !== "closed");
  return open.sort((a, b) => Number(b.state === "active") - Number(a.state === "active"));
}

/** What is in the open sprints. */
export function plannedQuery(
  project: ProjectOf,
  filters: IssueFilters,
  open: Sprint[],
): IssueQuery {
  return { ...filters, project_id: project.id, sprint_id: open.map((sprint) => sprint.id) };
}

export function calendarQuery(project: ProjectOf, filters: IssueFilters): IssueQuery {
  return { ...filters, project_id: project.id };
}

export function timelineQuery(
  project: ProjectOf,
  filters: IssueFilters,
  done: boolean,
): IssueQuery {
  return {
    ...filters,
    project_id: project.id,
    ...(!done && !filters.category && !filters.status_id && { category: ["!done"] }),
  };
}

/** The issues of every project. */
export function allQuery(
  filters: IssueFilters,
  { sort, done }: { sort: Sort; done: boolean },
): IssueQuery {
  return { ...filters, sort, ...(done || filters.category ? {} : { category: ["!done"] }) };
}

export const ownWithout = ["assignee_id"] as const;
/** What "My issues" adds to the filters. */
export const ownFilters: IssueFilters = { assignee_id: ["me"] };

export function ownQuery(
  filters: IssueFilters,
  options: { sort: Sort; done: boolean },
): IssueQuery {
  return allQuery({ ...filters, ...ownFilters }, options);
}

const typesOf = (project: { types: IssueType[] } | undefined, level: IssueType["level"]) =>
  project?.types.filter((type) => type.level === level).map((type) => type.id) ?? [];

/** Every epic of a project. Null for a project without a type for them. */
export function epicsQuery(project: Pick<Project, "id" | "types"> | undefined): IssueQuery | null {
  const types = typesOf(project, "epic");
  return types.length > 0 ? { project_id: project?.id, type_id: types } : null;
}

/** What can be the parent of a subtask. */
export function parentsQuery(project: Pick<Project, "id" | "types">): IssueQuery {
  return { project_id: project.id, type_id: withNegation(typesOf(project, "subtask"), true) };
}
