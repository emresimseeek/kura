import { useQuery } from "@tanstack/react-query";
import { api } from "./client";
import { useIssueAction } from "./issues";
import { keys } from "./keys";
import { useOptimisticMutation } from "./optimistic";
import type {
  AgentMCPServer,
  AgentMCPServerInput,
  AgentMCPServerPatch,
  AgentPause,
  AgentRun,
  Issue,
  Member,
  Question,
} from "./types";
import { useAction } from "./use-action";

/** Approves the plan of an agent or sends it back, which then goes on. The text becomes a comment. */
export function useDecidePlan() {
  return useIssueAction(
    ({ id, approve, text }: { id: string; approve: boolean; text?: string }) =>
      api.post<Question>(`/questions/${id}/${approve ? "approve" : "send-back"}`, { text }),
    { extraKeys: [["talks"]] },
  );
}

/** Stops the agent on one issue. It keeps the issue. */
export function useStopAgent() {
  return useIssueAction((id: string) => api.post<Issue>(`/issues/${id}/agent/stop`));
}

/** Stops all work of an own agent, in every workspace. The dialog shows the error. */
export function usePauseAgent() {
  return useAction(
    (id: string) => api.post<AgentPause>(`/agents/${id}/pause`),
    [["workspace"], ["issues"], ["issue"]],
  );
}

/** Lets an own agent work again, and on its stopped issues too if asked. The dialog shows the error. */
export function useResumeAgent() {
  return useAction(
    ({ id, startIssues }: { id: string; startIssues: boolean }) =>
      api.post<AgentPause>(`/agents/${id}/resume`, { start_issues: startIssues }),
    [["workspace"], ["issues"], ["issue"]],
  );
}

/**
 * Lets a program go on under another name of the same agent, with its open issues. The dialog shows
 * the error.
 */
export function useMergeName(workspaceId: string) {
  return useAction(
    ({ id, into }: { id: string; into: string }) =>
      api.post<Member>(`/workspaces/${workspaceId}/members/${id}/merge`, { into }),
    [["workspace"], ["issues"], ["issue"]],
  );
}

/** The times that agents worked on an issue, newest first. */
export function useRuns(issueId: string) {
  return useQuery({
    queryKey: keys.issueRuns(issueId),
    queryFn: ({ signal }) => api.get<AgentRun[]>(`/issues/${issueId}/runs`, undefined, signal),
  });
}

/** External documentation MCP servers configured by the signed-in person for their agents. */
export function useMCPServers() {
  return useQuery({
    queryKey: keys.mcpServers,
    queryFn: ({ signal }) => api.get<AgentMCPServer[]>("/me/mcp-servers", undefined, signal),
  });
}

/** Adds a custom HTTPS MCP server for the signed-in person's agents. */
export function useCreateMCPServer() {
  return useAction(
    (input: AgentMCPServerInput) => api.post<AgentMCPServer>("/me/mcp-servers", input),
    [keys.mcpServers],
  );
}

/** Updates a custom or built-in MCP server. Changing url drops the stored key unless key is sent. */
export function useUpdateMCPServer() {
  return useOptimisticMutation<{ id: string } & AgentMCPServerPatch, AgentMCPServer>({
    scope: "mcp-servers",
    filters: [{ queryKey: keys.mcpServers, exact: true }],
    mutationFn: ({ id, ...body }) => api.patch<AgentMCPServer>(`/me/mcp-servers/${id}`, body),
    fields: ({ id, name, url, key, enabled }, draft) => {
      if (enabled === undefined || name !== undefined || url !== undefined || key !== undefined) {
        return;
      }
      draft.setItem<AgentMCPServer>(keys.mcpServers, id, { enabled });
    },
    applyAnswer: (queryClient, updated, { name, url, key, enabled }) => {
      const enabledOnly =
        enabled !== undefined && name === undefined && url === undefined && key === undefined;
      queryClient.setQueryData<AgentMCPServer[]>(keys.mcpServers, (old) =>
        old?.map((server) =>
          server.id === updated.id
            ? enabledOnly
              ? { ...server, enabled: updated.enabled }
              : updated
            : server,
        ),
      );
    },
    invalidate: [keys.mcpServers],
  });
}

/** Removes a custom MCP server owned by the signed-in person. */
export function useDeleteMCPServer() {
  return useAction((id: string) => api.delete<void>(`/me/mcp-servers/${id}`), [keys.mcpServers]);
}
