import {
  queryOptions,
  useMutation,
  useQueries,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { useMemo } from "react";
import { useAccount } from "./account";
import { api } from "./client";
import { keys } from "./keys";
import type {
  Connection,
  Invitation,
  InvitationRole,
  Member,
  MemberUser,
  NewInvitation,
  Person,
  User,
  Workspace,
  WorkspaceAgent,
  WorkspaceRole,
} from "./types";
import { canManageWorkspace, canWriteWorkspace, useWorkspaces } from "./workspaces";

export function membersQuery(workspaceId: string) {
  return queryOptions({
    queryKey: keys.members(workspaceId),
    queryFn: ({ signal }) =>
      api.get<Member[]>(`/workspaces/${workspaceId}/members`, undefined, signal),
  });
}

/** People and agents of a workspace. */
export function useMembers(workspaceId: string) {
  return useQuery(membersQuery(workspaceId));
}

export function workspaceAgentsQuery(workspaceId: string) {
  return queryOptions({
    queryKey: keys.agents(workspaceId),
    queryFn: ({ signal }) =>
      api.get<WorkspaceAgent[]>(`/workspaces/${workspaceId}/agents`, undefined, signal),
  });
}

export function useWorkspaceAgents(workspaceId: string) {
  return useQuery(workspaceAgentsQuery(workspaceId));
}

export function workspaceConnectionsQuery(workspaceId: string) {
  return queryOptions({
    queryKey: keys.connections(workspaceId),
    queryFn: ({ signal }) =>
      api.get<Connection[]>(`/workspaces/${workspaceId}/connections`, undefined, signal),
  });
}

export function useWorkspaceConnections(workspaceId: string) {
  return useQuery(workspaceConnectionsQuery(workspaceId));
}

export function peopleQuery(workspaceId: string) {
  return queryOptions({
    queryKey: keys.people(workspaceId),
    queryFn: ({ signal }) =>
      api.get<Person[]>(`/workspaces/${workspaceId}/people`, undefined, signal),
  });
}

/**
 * Finds the person behind an ID, former members included. Undefined while loading, and for null,
 * which belongs to a deleted account.
 */
export function useFindUser(
  workspaceId: string,
): (id: string | null | undefined) => Person | undefined {
  const { data } = useQuery(peopleQuery(workspaceId));
  return useMemo(() => {
    const people = new Map(data?.map((person) => [person.id, person]));
    return (id) => (id ? people.get(id) : undefined);
  }, [data]);
}

export interface WorkspaceAccess {
  /** Issues and pages in projects that allow it. */
  write: boolean;
  /** What belongs to no project: labels, agents, shared templates, the shared wiki, new projects. */
  writeShared: boolean;
  /** Settings, members and invitations. */
  manage: boolean;
  /**
   * Sees only some projects, and neither the shared wiki nor workspace templates.
   * Undefined until it is known.
   */
  limited: boolean | undefined;
}

/** What the signed-in person may do in a workspace. A project has its own access. */
export function useWorkspaceAccess(workspace: Workspace): WorkspaceAccess {
  const account = useAccount();
  const manage = canManageWorkspace(workspace);
  // Only members and viewers can be limited.
  const members = useQuery({ ...membersQuery(workspace.id), enabled: !manage });
  const own = members.data?.find((member) => member.user.id === account.id);
  const limited = manage || members.isError ? false : members.data && (own?.limited ?? false);
  const write = canWriteWorkspace(workspace);
  return { write, manage, limited, writeShared: write && limited === false };
}

/** The workspaces the signed-in person can add a project to. */
export function useWritableWorkspaces(): Workspace[] {
  const account = useAccount();
  const { data = [] } = useWorkspaces();
  const members = useQueries({
    queries: data.map((workspace) => ({
      ...membersQuery(workspace.id),
      enabled: canWriteWorkspace(workspace) && !canManageWorkspace(workspace),
    })),
  });
  return data.filter((workspace, index) => {
    if (canManageWorkspace(workspace)) return true;
    const own = members[index]?.data?.find((member) => member.user.id === account.id);
    return canWriteWorkspace(workspace) && own?.limited === false;
  });
}

function useMembersChange<Input, Result>(
  workspaceId: string,
  mutationFn: (input: Input) => Promise<Result>,
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn,
    // The change can be about the person's own role, and projects list their members too.
    onSuccess: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.members(workspaceId) }),
        queryClient.invalidateQueries({ queryKey: keys.agents(workspaceId) }),
        queryClient.invalidateQueries({ queryKey: keys.connections(workspaceId) }),
        queryClient.invalidateQueries({ queryKey: keys.people(workspaceId) }),
        queryClient.invalidateQueries({ queryKey: keys.workspaces }),
        queryClient.invalidateQueries({ queryKey: ["project"] }),
      ]),
  });
}

export interface MemberInput {
  userId: string;
  role?: WorkspaceRole;
  /** With project_ids. Only a member or viewer can be limited. */
  limited?: boolean;
  project_ids?: string[];
}

export function useUpdateMember(workspaceId: string) {
  return useMembersChange(workspaceId, ({ userId, ...input }: MemberInput) =>
    api.patch<Member>(`/workspaces/${workspaceId}/members/${userId}`, input),
  );
}

/** With the person's own ID it leaves the workspace. */
export function useRemoveMember(workspaceId: string) {
  return useMembersChange(workspaceId, (userId: string) =>
    api.delete(`/workspaces/${workspaceId}/members/${userId}`),
  );
}

export function useCreateAgent(workspaceId: string) {
  return useMembersChange(workspaceId, (input: { name: string; program?: string }) =>
    api.post<Member>(`/workspaces/${workspaceId}/agents`, input),
  );
}

/** Gives an agent or the name of a program another name or program. Renaming ends any offer for one. */
export function useRenameAgent(workspaceId: string) {
  return useMembersChange(
    workspaceId,
    ({ id, name, program }: { id: string; name?: string; program?: string }) =>
      api.patch<User>(`/agents/${id}`, { name, program }),
  );
}

/** Declines `suggested_name`, which is not offered again. */
export function useKeepAgentName(workspaceId: string) {
  return useMembersChange(workspaceId, (id: string) =>
    api.patch<User>(`/agents/${id}`, { keep_name: true }),
  );
}

/** The names that programs of an agent work under, without the agent itself. */
export const namesOf = (members: Member[], agentId: string | undefined): MemberUser[] =>
  members.map((member) => member.user).filter((user) => agentId && user.program_of === agentId);

export function useInvitations(workspaceId: string) {
  return useQuery({
    queryKey: keys.invitations(workspaceId),
    queryFn: ({ signal }) =>
      api.get<Invitation[]>(`/workspaces/${workspaceId}/invitations`, undefined, signal),
  });
}

export interface InvitationInput {
  email: string;
  role: InvitationRole;
  /** Limits a member or viewer to these projects. */
  project_ids?: string[];
}

/** The answer holds the invitation link. The server shows it only this once. */
export function useCreateInvitation(workspaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: InvitationInput) =>
      api.post<NewInvitation>(`/workspaces/${workspaceId}/invitations`, input),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.invitations(workspaceId) }),
  });
}

export function useDeleteInvitation(workspaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.delete(`/invitations/${id}`),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.invitations(workspaceId) }),
  });
}

/** Makes a new link, shown only this once. The old one stops working. */
export function useRenewInvitation(workspaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.post<NewInvitation>(`/invitations/${id}/renew`),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.invitations(workspaceId) }),
  });
}
