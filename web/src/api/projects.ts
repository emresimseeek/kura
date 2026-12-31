import {
  type QueryClient,
  type QueryFilters,
  queryOptions,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import { pickDefined, useOptimisticMutation } from "./optimistic";
import { dropVanished, patchQueryData } from "./query-client";
import type {
  Color,
  CustomField,
  CustomFieldType,
  FieldValue,
  IssueType,
  IssueTypeLevel,
  ParentDone,
  Project,
  ProjectDetail,
  ProjectMember,
  ProjectMoveResult,
  ProjectRole,
  Status,
  StatusCategory,
  Transition,
  TransitionInput,
  Visibility,
} from "./types";

type ProjectState = Pick<Project, "access" | "archived_at">;

/** Issues, pages, sprints and the like. An archived project is read-only. */
export function canWriteProject(project: ProjectState): boolean {
  return project.access !== "read" && project.archived_at === null;
}

/** Settings, members, statuses, types, transitions, fields and permanent deletion. */
export function canManageProject(project: Pick<Project, "access">): boolean {
  return project.access === "manage";
}

/** Includes archived projects. */
export function projectsQuery(workspaceId: string) {
  return queryOptions({
    queryKey: keys.projects(workspaceId),
    queryFn: async ({ client, queryKey, signal }) => {
      const path = `/workspaces/${workspaceId}/projects`;
      const projects = await api.get<Project[]>(path, { archived: true }, signal);
      dropVanished(client, queryKey, projects);
      return projects;
    },
  });
}

const withoutArchived = (projects: Project[]) =>
  projects.filter((project) => project.archived_at === null);

export function useProjects(workspaceId: string, options: { archived?: boolean } = {}) {
  return useQuery({
    ...projectsQuery(workspaceId),
    select: options.archived ? undefined : withoutArchived,
  });
}

export function projectQuery(id: string) {
  return queryOptions({
    queryKey: keys.project(id),
    queryFn: ({ signal }) => api.get<ProjectDetail>(`/projects/${id}`, undefined, signal),
  });
}

/** With statuses, types, transitions, fields and members. */
export function useProjectDetail(id: string | undefined) {
  return useQuery({ ...projectQuery(id ?? ""), enabled: id !== undefined });
}

export interface ProjectCreate {
  name: string;
  /** Made from the name when it is left out. */
  key?: string;
  description?: string;
  icon?: string;
  /** The ID of a project of the workspace whose settings the new one gets. */
  copy_from?: string;
}

export interface ProjectInput extends Partial<Omit<ProjectCreate, "copy_from">> {
  visibility?: Visibility;
  sprints_enabled?: boolean;
  agent_approval?: boolean;
  agent_text?: string;
  release_auto?: boolean;
  public_release_notes?: boolean;
  agent_quiet_minutes?: number;
  agent_take_back?: boolean;
  agents_run?: boolean;
  agents_rights?: "local" | "pull_request" | "full";
  agents_build?: boolean;
  agents_browser?: boolean;
  agents_coauthor?: boolean;
  build_minutes?: number;
  build_setup?: string;
  build_net_list?: boolean;
  build_net_hosts?: string[];
  agents_internet?: "off" | "docs" | "read" | "open";
  agents_found?: "backlog" | "todo";
  agents_new_issues?: number;
  agents_ci_attempts?: number;
  agents_at_once?: number;
  agents_answer?: "people" | "above";
  agents_side?: boolean;
  agents_plans?: "people" | "above";
  agents_lead_watch?: boolean;
  agents_release?: "person" | "top_agent";
  agents_release_minutes?: number;
  agents_merge?: "person" | "auto" | "top_agent";
  agents_follow?: "never" | "needed" | "always";
  agents_stack?: boolean;
  agents_reviewer_id?: string;
  agents_review_rounds?: number;
  agents_month_tokens?: number;
  parent_done?: ParentDone;
  archive_after_days?: number;
  sprints_auto?: boolean;
  archived?: boolean;
  after_id?: string;
}

/** The form shows the error itself, so there is no toast. */
export function useCreateProject(workspaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: ProjectCreate) =>
      api.post<ProjectDetail>(`/workspaces/${workspaceId}/projects`, input),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.workspace(workspaceId) }),
    meta: { silent: true },
  });
}

/** A change to one project. The project, the project lists and the issue lists load again. */
function useProjectChange<Input, Result>(
  projectId: string,
  mutationFn: (input: Input) => Promise<Result>,
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn,
    onSuccess: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.project(projectId) }),
        queryClient.invalidateQueries({ queryKey: ["workspace"] }),
        queryClient.invalidateQueries({ queryKey: ["issues"] }),
      ]),
  });
}

const projectSwitchFields = [
  "sprints_enabled",
  "sprints_auto",
  "agent_approval",
  "agent_take_back",
  "release_auto",
  "public_release_notes",
  "agents_run",
  "agents_stack",
  "agents_side",
  "agents_lead_watch",
  "agents_coauthor",
  "agents_build",
  "agents_browser",
  "build_net_list",
] as const;

const projectListsFilter: QueryFilters = {
  predicate: (query) => query.queryKey[0] === "workspace" && query.queryKey[2] === "projects",
};

function projectScopeFilters(projectId: string): readonly QueryFilters[] {
  return [{ queryKey: keys.project(projectId), exact: true }, projectListsFilter];
}

function patchProjectCaches(
  queryClient: QueryClient,
  projectId: string,
  updater: <T extends Project>(project: T) => T,
) {
  patchQueryData<ProjectDetail>(queryClient, keys.project(projectId), (old) => old && updater(old));
  for (const [queryKey, list] of queryClient.getQueriesData<Project[]>({
    predicate: (query) => query.queryKey[0] === "workspace" && query.queryKey[2] === "projects",
  })) {
    if (!list?.some((item) => item.id === projectId)) continue;
    patchQueryData<Project[]>(
      queryClient,
      queryKey,
      list.map((item) => (item.id === projectId ? updater(item) : item)),
    );
  }
}

export function useUpdateProject(projectId: string) {
  return useOptimisticMutation<ProjectInput, ProjectDetail>({
    scope: `project:${projectId}`,
    filters: projectScopeFilters(projectId),
    mutationFn: (input) => api.patch<ProjectDetail>(`/projects/${projectId}`, input),
    fields: (input, draft) => {
      const changes = pickDefined(input, projectSwitchFields);
      if (!changes) return;
      draft.set<ProjectDetail>(keys.project(projectId), changes);
      draft.setAllItems<Project>(projectListsFilter, projectId, changes);
    },
    applyAnswer: (queryClient, saved) => {
      const {
        agent_text: _a,
        transitions: _t,
        fields: _f,
        members: _m,
        agents_month_tokens_used: _u,
        build_no_worker: _b,
        space_id: _s,
        required_fields: _r,
        ...summary
      } = saved;
      queryClient.setQueryData(keys.project(projectId), saved);
      for (const [queryKey, list] of queryClient.getQueriesData<Project[]>({
        predicate: (query) => query.queryKey[0] === "workspace" && query.queryKey[2] === "projects",
      })) {
        if (!list?.some((item) => item.id === projectId)) continue;
        patchQueryData<Project[]>(
          queryClient,
          queryKey,
          list.map((item) => (item.id === projectId ? summary : item)),
        );
      }
    },
    invalidate: [keys.project(projectId), ["workspace"], ["issues"]],
  });
}

/** How many issues archive_after_days would archive now with this value. */
export function useArchivableCount(projectId: string, days: number) {
  return useQuery({
    queryKey: keys.archivable(projectId, days),
    queryFn: ({ signal }) =>
      api.get<{ count: number }>(
        `/projects/${projectId}/issues/archive-done`,
        { after_days: days },
        signal,
      ),
    select: ({ count }) => count,
    staleTime: 0,
  });
}

/** Changes the order everyone sees in the workspace. */
export function useReorderProjects(workspaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, afterId }: { id: string; afterId: string }) =>
      api.patch(`/projects/${id}`, { after_id: afterId }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.projects(workspaceId) }),
  });
}

/**
 * Moves the project to another workspace, with its wiki, files and history. The answer says how
 * many issues lost their assignee.
 */
export function useMoveProject(
  projectId: string,
  /** Opens the new address, before the old workspace loads again without the project. */
  onMoved: (project: ProjectDetail, unassigned: number) => Promise<unknown>,
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: { workspace_id: string; key?: string }) =>
      api.post<ProjectMoveResult>(`/projects/${projectId}/move`, input),
    onSuccess: async ({ project, unassigned }, input) => {
      // A list without the project would show that it does not exist.
      queryClient.removeQueries({ queryKey: keys.projects(input.workspace_id) });
      await onMoved(project, unassigned);
      // Two workspaces changed, and so did the addresses of the issues and pages.
      await queryClient.invalidateQueries();
    },
    meta: { silent: true },
  });
}

/** Immediate and permanent. */
export function useDeleteProject(workspaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.delete(`/projects/${id}`),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.workspace(workspaceId) }),
  });
}

export function useSetProjectMember(projectId: string) {
  return useProjectChange(projectId, (input: { userId: string; role: ProjectRole }) =>
    api.put<ProjectMember>(`/projects/${projectId}/members/${input.userId}`, { role: input.role }),
  );
}

export function useRemoveProjectMember(projectId: string) {
  return useProjectChange(projectId, (userId: string) =>
    api.delete(`/projects/${projectId}/members/${userId}`),
  );
}

export interface StatusInput {
  /** Leave it out to create a new one. */
  id?: string;
  name?: string;
  category?: StatusCategory;
  color?: Color;
  icon?: string;
  waits_for_person?: boolean;
  after_id?: string;
}

export interface IssueTypeInput {
  id?: string;
  name?: string;
  icon?: string;
  level?: IssueTypeLevel;
  /** Agents need an approved plan first. Not for subtasks. */
  plan_first?: boolean;
  after_id?: string;
}

export interface CustomFieldInput {
  id?: string;
  name?: string;
  /** Only for a new field. */
  type?: CustomFieldType;
  options?: string[];
  /** Options that stay on issues that have them but are not offered any more. */
  hidden_options?: string[];
  default_value?: FieldValue;
  required?: boolean;
  after_id?: string;
}

function save<Result>(projectId: string, kind: "statuses" | "types" | "fields") {
  return ({ id, ...input }: { id?: string }) =>
    id
      ? api.patch<Result>(`/${kind}/${id}`, input)
      : api.post<Result>(`/projects/${projectId}/${kind}`, input);
}

export function useSaveStatus(projectId: string) {
  return useProjectChange<StatusInput, Status>(projectId, save(projectId, "statuses"));
}

/** Issues in the deleted status move to moveTo, which the server needs when there are any. */
export function useDeleteStatus(projectId: string) {
  return useProjectChange(projectId, (input: { id: string; moveTo?: string }) =>
    api.delete(`/statuses/${input.id}`, { move_to: input.moveTo }),
  );
}

export function useSaveIssueType(projectId: string) {
  const send = save<IssueType>(projectId, "types");
  return useOptimisticMutation<IssueTypeInput, IssueType>({
    scope: `project:${projectId}`,
    filters: projectScopeFilters(projectId),
    mutationFn: send,
    fields: (input, draft, queryClient) => {
      if (
        !input.id ||
        input.plan_first === undefined ||
        input.name !== undefined ||
        input.icon !== undefined ||
        input.level !== undefined ||
        input.after_id !== undefined
      ) {
        return;
      }
      const { id, plan_first } = input;
      const existing = queryClient
        .getQueryData<ProjectDetail>(keys.project(projectId))
        ?.types.find((type) => type.id === id);
      const value = plan_first ? (existing?.plan_first_at ?? Date.now()) : null;
      const writeTypes = (types: IssueType[], next: number | null) => {
        const index = types.findIndex((type) => type.id === id);
        const current = types[index];
        if (!current || Object.is(current.plan_first_at, next)) return types;
        const copy = types.slice();
        copy[index] = { ...current, plan_first_at: next };
        return copy;
      };
      draft.setAllSlots<ProjectDetail, number | null>(
        { queryKey: keys.project(projectId), exact: true },
        `type:${id}:plan_first_at`,
        (project) => project.types.find((type) => type.id === id)?.plan_first_at,
        (project, next) => {
          const types = writeTypes(project.types, next);
          return types === project.types ? project : { ...project, types };
        },
        value,
      );
      draft.setAllSlots<Project[], number | null>(
        projectListsFilter,
        `project:${projectId}:type:${id}:plan_first_at`,
        (list) =>
          list.find((project) => project.id === projectId)?.types.find((type) => type.id === id)
            ?.plan_first_at,
        (list, next) => {
          const index = list.findIndex((project) => project.id === projectId);
          const project = list[index];
          if (!project) return list;
          const types = writeTypes(project.types, next);
          if (types === project.types) return list;
          const copy = list.slice();
          copy[index] = { ...project, types };
          return copy;
        },
        value,
      );
    },
    applyAnswer: (queryClient, saved, input) => {
      if (!input.id) return;
      patchProjectCaches(queryClient, projectId, (project) => ({
        ...project,
        types: project.types.map((type) => (type.id === saved.id ? saved : type)),
      }));
    },
    invalidate: [keys.project(projectId), ["workspace"], ["issues"]],
  });
}

export function useDeleteIssueType(projectId: string) {
  return useProjectChange(projectId, (input: { id: string; moveTo?: string }) =>
    api.delete(`/types/${input.id}`, { move_to: input.moveTo }),
  );
}

export function useSaveField(projectId: string) {
  return useProjectChange<CustomFieldInput, CustomField>(projectId, save(projectId, "fields"));
}

export function useDeleteField(projectId: string) {
  return useProjectChange(projectId, (id: string) => api.delete(`/fields/${id}`));
}

/** Replaces the whole list. An empty list allows every move. */
export function useSetTransitions(projectId: string) {
  return useProjectChange(projectId, (transitions: TransitionInput[]) =>
    api.put<Transition[]>(`/projects/${projectId}/transitions`, transitions),
  );
}
