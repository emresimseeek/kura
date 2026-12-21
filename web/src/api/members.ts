import { queryOptions, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { Invitation, Member, NewInvitation, User, WorkspaceRole } from "./types";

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

/** Finds a user by ID. Undefined while loading and for people who left the workspace. */
export function useFindUser(
  workspaceId: string,
): (id: string | null | undefined) => User | undefined {
  const { data } = useMembers(workspaceId);
  return (id) => (id ? data?.find((member) => member.user.id === id)?.user : undefined);
}

function useMembersChange<Input, Result>(
  workspaceId: string,
  mutationFn: (input: Input) => Promise<Result>,
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.members(workspaceId) }),
  });
}

export function useUpdateMember(workspaceId: string) {
  return useMembersChange(workspaceId, (input: { userId: string; role: WorkspaceRole }) =>
    api.patch(`/workspaces/${workspaceId}/members/${input.userId}`, { role: input.role }),
  );
}

export function useRemoveMember(workspaceId: string) {
  return useMembersChange(workspaceId, (userId: string) =>
    api.delete(`/workspaces/${workspaceId}/members/${userId}`),
  );
}

export function useCreateAgent(workspaceId: string) {
  return useMembersChange(workspaceId, (name: string) =>
    api.post<Member>(`/workspaces/${workspaceId}/agents`, { name }),
  );
}

export function useRenameAgent(workspaceId: string) {
  return useMembersChange(workspaceId, (input: { id: string; name: string }) =>
    api.patch<User>(`/agents/${input.id}`, { name: input.name }),
  );
}

export function useInvitations(workspaceId: string) {
  return useQuery({
    queryKey: keys.invitations(workspaceId),
    queryFn: ({ signal }) =>
      api.get<Invitation[]>(`/workspaces/${workspaceId}/invitations`, undefined, signal),
  });
}

/** The answer holds the invitation link. The server shows it only this once. */
export function useCreateInvitation(workspaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: { email: string; role: WorkspaceRole }) =>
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
