import { queryOptions, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type {
  ImportCheckInput,
  ImportConnection,
  ImportConnectionInput,
  ImportNote,
  ImportRun,
  ImportSourceProject,
  JiraImportReport,
  JiraMappingInput,
  JiraStartInput,
} from "./types";

const isActive = (run: { state: ImportRun["state"] }) =>
  run.state === "running" || run.state === "waiting";

export function importConnectionsQuery(workspaceId: string) {
  return queryOptions({
    queryKey: keys.importConnections(workspaceId),
    queryFn: ({ signal }) =>
      api.get<ImportConnection[]>(
        `/workspaces/${workspaceId}/import-connections`,
        undefined,
        signal,
      ),
  });
}

export function useImportConnections(workspaceId: string, enabled = true) {
  return useQuery({ ...importConnectionsQuery(workspaceId), enabled });
}

export function useImportConnection(id: string | undefined) {
  return useQuery({
    queryKey: keys.importConnection(id ?? ""),
    queryFn: ({ signal }) =>
      api.get<ImportConnection>(`/import-connections/${id}`, undefined, signal),
    enabled: Boolean(id),
  });
}

export function useImportSourceProjects(connectionId: string | undefined, enabled = true) {
  return useQuery({
    queryKey: keys.importSourceProjects(connectionId ?? ""),
    queryFn: ({ signal }) =>
      api.get<ImportSourceProject[]>(
        `/import-connections/${connectionId}/projects`,
        undefined,
        signal,
      ),
    enabled: Boolean(connectionId) && enabled,
    retry: false,
  });
}

export function importsQuery(workspaceId: string) {
  return queryOptions({
    queryKey: keys.imports(workspaceId),
    queryFn: ({ signal }) =>
      api.get<ImportRun[]>(`/workspaces/${workspaceId}/imports`, undefined, signal),
    refetchInterval: (query) => (query.state.data?.some(isActive) ? 1500 : false),
  });
}

export function useImports(workspaceId: string, enabled = true) {
  return useQuery({ ...importsQuery(workspaceId), enabled });
}

export function useImportRun(id: string | undefined) {
  return useQuery({
    queryKey: keys.importRun(id ?? ""),
    queryFn: ({ signal }) => api.get<ImportRun>(`/imports/${id}`, undefined, signal),
    enabled: Boolean(id),
    refetchInterval: (query) => (query.state.data && isActive(query.state.data) ? 1000 : false),
  });
}

export function useImportReport(id: string | undefined, enabled = true) {
  return useQuery({
    queryKey: keys.importReport(id ?? ""),
    queryFn: ({ signal }) => api.get<JiraImportReport>(`/imports/${id}/report`, undefined, signal),
    enabled: Boolean(id) && enabled,
  });
}

export function useImportNotes(id: string | undefined, reason = "", enabled = true) {
  return useQuery({
    queryKey: keys.importNotes(id ?? "", reason),
    queryFn: ({ signal }) =>
      api.get<ImportNote[]>(
        `/imports/${id}/notes`,
        reason ? { reason, limit: 200 } : { limit: 200 },
        signal,
      ),
    enabled: Boolean(id) && enabled,
  });
}

export function useConnectImport(workspaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: ImportConnectionInput) =>
      api.post<ImportConnection>(`/workspaces/${workspaceId}/import-connections`, input),
    onSuccess: (connection) => {
      queryClient.setQueryData(keys.importConnection(connection.id), connection);
      return queryClient.invalidateQueries({ queryKey: keys.importConnections(workspaceId) });
    },
  });
}

export function useUpdateImportToken(workspaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ connectionId, token }: { connectionId: string; token: string }) =>
      api.put<ImportConnection>(`/import-connections/${connectionId}/token`, { token }),
    onSuccess: (connection) => {
      queryClient.setQueryData(keys.importConnection(connection.id), connection);
      return Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.importConnections(workspaceId) }),
        queryClient.invalidateQueries({ queryKey: keys.importSourceProjects(connection.id) }),
      ]);
    },
  });
}

export function useDeleteImportConnection(workspaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (connectionId: string) => api.delete(`/import-connections/${connectionId}`),
    onSuccess: (_, connectionId) => {
      queryClient.removeQueries({ queryKey: keys.importConnection(connectionId) });
      queryClient.removeQueries({ queryKey: keys.importSourceProjects(connectionId) });
      return Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.importConnections(workspaceId) }),
        queryClient.invalidateQueries({ queryKey: keys.imports(workspaceId) }),
        queryClient.invalidateQueries({ queryKey: ["imports", "item"] }),
      ]);
    },
  });
}

export function useStartImportCheck(workspaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ connectionId, input }: { connectionId: string; input: ImportCheckInput }) =>
      api.post<ImportRun>(`/import-connections/${connectionId}/check`, input),
    onSuccess: (run) => {
      queryClient.setQueryData(keys.importRun(run.id), run);
      return queryClient.invalidateQueries({ queryKey: keys.imports(workspaceId) });
    },
  });
}

export function useUpdateImportMapping(workspaceId: string, id: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: JiraMappingInput) => api.patch<ImportRun>(`/imports/${id}/mapping`, input),
    onSuccess: (run) => {
      queryClient.setQueryData(keys.importRun(run.id), run);
      return queryClient.invalidateQueries({ queryKey: keys.imports(workspaceId) });
    },
  });
}

export function useStartImport(workspaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, input }: { id: string; input: JiraStartInput }) =>
      api.post<ImportRun>(`/imports/${id}/start`, input),
    onSuccess: (run) => {
      queryClient.setQueryData(keys.importRun(run.id), run);
      return Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.imports(workspaceId) }),
        queryClient.invalidateQueries({ queryKey: keys.projects(workspaceId) }),
        run.connection_id
          ? queryClient.invalidateQueries({ queryKey: keys.importConnection(run.connection_id) })
          : undefined,
      ]);
    },
  });
}

export function useStopImport(workspaceId: string, id: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.post<ImportRun>(`/imports/${id}/stop`, {}),
    onSuccess: (run) => {
      queryClient.setQueryData(keys.importRun(run.id), run);
      return Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.imports(workspaceId) }),
        run.connection_id
          ? queryClient.invalidateQueries({ queryKey: keys.importConnection(run.connection_id) })
          : undefined,
      ]);
    },
  });
}

export function useResumeImport(workspaceId: string, id: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.post<ImportRun>(`/imports/${id}/resume`, {}),
    onSuccess: (run) => {
      queryClient.setQueryData(keys.importRun(run.id), run);
      return Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.imports(workspaceId) }),
        run.connection_id
          ? queryClient.invalidateQueries({ queryKey: keys.importConnection(run.connection_id) })
          : undefined,
      ]);
    },
  });
}

export function useDeleteImport(workspaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.delete(`/imports/${id}`),
    onSuccess: (_, id) => {
      queryClient.removeQueries({ queryKey: keys.importRun(id) });
      queryClient.removeQueries({ queryKey: keys.importReport(id) });
      queryClient.removeQueries({ queryKey: keys.importNotes(id) });
      return Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.imports(workspaceId) }),
        queryClient.invalidateQueries({ queryKey: keys.importConnections(workspaceId) }),
      ]);
    },
  });
}
