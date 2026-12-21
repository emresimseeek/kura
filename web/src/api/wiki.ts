import {
  type QueryClient,
  queryOptions,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type {
  Comment,
  IssueList,
  Page,
  PageCreate,
  PageInput,
  PageMove,
  PageNode,
  Revision,
  Space,
  StoredFile,
  Template,
} from "./types";

export function spacesQuery(workspaceId: string) {
  return queryOptions({
    queryKey: keys.spaces(workspaceId),
    queryFn: ({ signal }) =>
      api.get<Space[]>(`/workspaces/${workspaceId}/spaces`, undefined, signal),
  });
}

export function useSpaces(workspaceId: string) {
  return useQuery(spacesQuery(workspaceId));
}

/** Flat list in rank order. With archived, archived pages are part of it. */
export function usePages(spaceId: string | undefined, archived = false) {
  return useQuery({
    queryKey: archived ? keys.archivedPages(spaceId ?? "") : keys.pages(spaceId ?? ""),
    queryFn: ({ signal }) =>
      api.get<PageNode[]>(`/spaces/${spaceId}/pages`, { archived: archived || undefined }, signal),
    enabled: spaceId !== undefined,
  });
}

export function pageQuery(id: string) {
  return queryOptions({
    queryKey: keys.page(id),
    queryFn: ({ signal }) => api.get<Page>(`/pages/${id}`, undefined, signal),
  });
}

export function usePage(id: string) {
  return useQuery(pageQuery(id));
}

/** A change to one page can show in every tree and in the pages that link to it. */
function refreshPages(queryClient: QueryClient) {
  return Promise.all([
    queryClient.invalidateQueries({ queryKey: ["pages"] }),
    queryClient.invalidateQueries({ queryKey: ["page"] }),
  ]);
}

export function useCreatePage(spaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: PageCreate) => api.post<Page>(`/spaces/${spaceId}/pages`, input),
    meta: { silent: true },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["pages"] }),
  });
}

export function useUpdatePage(id: string, options: { silent?: boolean } = {}) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: PageInput) => api.patch<Page>(`/pages/${id}`, input),
    meta: { silent: options.silent },
    onSuccess: (page) => {
      queryClient.setQueryData(keys.page(id), page);
      void refreshPages(queryClient);
    },
  });
}

export function useMovePage() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, ...move }: PageMove & { id: string }) =>
      api.post<PageNode>(`/pages/${id}/move`, move),
    onSettled: () => refreshPages(queryClient),
  });
}

/** Copies one page, without the pages below it, and places the copy right after it. */
export function useDuplicatePage() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ id, title }: { id: string; title: (original: string) => string }) => {
      const source = await api.get<Page>(`/pages/${id}`);
      const copy = await api.post<Page>(`/spaces/${source.space_id}/pages`, {
        title: title(source.title),
        parent_id: source.parent_id ?? undefined,
        body: source.body,
        icon: source.icon,
        state: source.state,
      } satisfies PageCreate);
      await api.post(`/pages/${copy.id}/move`, { after_id: source.id } satisfies PageMove);
      if (source.label_ids.length > 0) {
        await api.patch(`/pages/${copy.id}`, { label_ids: source.label_ids } satisfies PageInput);
      }
      return copy;
    },
    onSettled: () => refreshPages(queryClient),
  });
}

export function useTrashPage() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.delete(`/pages/${id}`),
    meta: { silent: true },
    onSuccess: () => refreshPages(queryClient),
  });
}

/** Without a revision it takes the page out of the trash. */
export function useRestorePage(id: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (revision?: number) =>
      api.post<Page>(`/pages/${id}/restore`, revision === undefined ? undefined : { revision }),
    onSuccess: (page) => {
      queryClient.setQueryData(keys.page(id), page);
      return refreshPages(queryClient);
    },
  });
}

export function useRevisions(pageId: string) {
  return useQuery({
    queryKey: keys.pageRevisions(pageId),
    queryFn: ({ signal }) => api.get<Revision[]>(`/pages/${pageId}/revisions`, undefined, signal),
  });
}

export function useRevision(pageId: string, revision: number | undefined) {
  return useQuery({
    queryKey: keys.pageRevision(pageId, revision ?? 0),
    queryFn: ({ signal }) =>
      api.get<Revision>(`/pages/${pageId}/revisions/${revision}`, undefined, signal),
    enabled: revision !== undefined,
  });
}

export function useWatchPage(id: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (watch: boolean) =>
      watch ? api.put(`/pages/${id}/watch`) : api.delete(`/pages/${id}/watch`),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.page(id) }),
  });
}

/** Issues of the workspace that match a search, for linking one to a page. */
export function useIssueMatches(workspaceId: string, q: string) {
  const query = { q, limit: 20 };
  return useQuery({
    queryKey: keys.issueList(workspaceId, query),
    queryFn: ({ signal }) => api.get<IssueList>(`/workspaces/${workspaceId}/issues`, query, signal),
    enabled: q !== "",
  });
}

export function usePageIssueLink(pageId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ issueId, linked }: { issueId: string; linked: boolean }) => {
      const path = `/pages/${pageId}/issues/${issueId}`;
      return linked ? api.post(path) : api.delete(path);
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.page(pageId) }),
  });
}

export function usePageFiles(pageId: string) {
  const queryClient = useQueryClient();
  const refresh = () => queryClient.invalidateQueries({ queryKey: keys.page(pageId) });
  return {
    upload: useMutation({
      mutationFn: (file: File) => api.upload<StoredFile>(`/pages/${pageId}/files`, file),
      onSuccess: refresh,
    }),
    remove: useMutation({
      mutationFn: (fileId: string) => api.delete(`/files/${fileId}`),
      meta: { silent: true },
      onSuccess: refresh,
    }),
  };
}

export function usePageComments(pageId: string) {
  return useQuery({
    queryKey: keys.pageComments(pageId),
    queryFn: ({ signal }) => api.get<Comment[]>(`/pages/${pageId}/comments`, undefined, signal),
  });
}

export function usePageCommentChanges(pageId: string) {
  const queryClient = useQueryClient();
  const onSuccess = () => queryClient.invalidateQueries({ queryKey: keys.pageComments(pageId) });
  return {
    add: useMutation({
      mutationFn: (input: { body: string; parent_id?: string }) =>
        api.post(`/pages/${pageId}/comments`, input),
      meta: { silent: true },
      onSuccess,
    }),
    update: useMutation({
      mutationFn: ({ id, ...input }: { id: string; body?: string; resolved?: boolean }) =>
        api.patch(`/comments/${id}`, input),
      onSuccess,
    }),
    remove: useMutation({
      mutationFn: (id: string) => api.delete(`/comments/${id}`),
      meta: { silent: true },
      onSuccess,
    }),
  };
}

export function useTemplates(workspaceId: string) {
  return useQuery({
    queryKey: keys.templates(workspaceId),
    queryFn: ({ signal }) =>
      api.get<Template[]>(`/workspaces/${workspaceId}/templates`, undefined, signal),
  });
}

export interface TemplateInput {
  name: string;
  icon: string;
  body: string;
  project_id?: string;
}

export function useTemplateChanges(workspaceId: string) {
  const queryClient = useQueryClient();
  const onSuccess = () => queryClient.invalidateQueries({ queryKey: keys.templates(workspaceId) });
  return {
    save: useMutation({
      mutationFn: ({ id, ...input }: TemplateInput & { id?: string }) =>
        id
          ? api.patch<Template>(`/templates/${id}`, input)
          : api.post<Template>(`/workspaces/${workspaceId}/templates`, input),
      meta: { silent: true },
      onSuccess,
    }),
    move: useMutation({
      mutationFn: ({ id, afterId }: { id: string; afterId: string }) =>
        api.patch<Template>(`/templates/${id}`, { after_id: afterId }),
      onSuccess,
    }),
    remove: useMutation({
      mutationFn: (id: string) => api.delete(`/templates/${id}`),
      meta: { silent: true },
      onSuccess,
    }),
  };
}
