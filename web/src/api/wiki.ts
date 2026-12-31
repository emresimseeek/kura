import {
  type QueryClient,
  queryOptions,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "./client";
import { completed } from "./completion";
import { keys } from "./keys";
import { useOptimisticMutation } from "./optimistic";
import type {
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
  TemplateInput,
  WikiImport,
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

/** Who may read the wiki without signing in. */
export function useSetPublicWiki(workspaceId: string, spaceId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (public_wiki: boolean) => api.patch<Space>(`/spaces/${spaceId}`, { public_wiki }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.spaces(workspaceId) }),
  });
}

/** Who may read one page without signing in. */
export function useSetPagePublic(id: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: { public: boolean; with_children: boolean }) =>
      api.put<Page>(`/pages/${id}/public`, input),
    onSuccess: (page) => {
      queryClient.setQueryData(keys.page(id), page);
      return refreshPages(queryClient);
    },
  });
}

/** Flat list in rank order. With archived, archived pages are part of it. */
export function pagesQuery(spaceId: string | undefined, archived = false) {
  return queryOptions({
    queryKey: archived ? keys.archivedPages(spaceId ?? "") : keys.pages(spaceId ?? ""),
    queryFn: ({ signal }) =>
      api.get<PageNode[]>(`/spaces/${spaceId}/pages`, { archived: archived || undefined }, signal),
    enabled: spaceId !== undefined,
  });
}

export function usePages(spaceId: string | undefined, archived = false) {
  return useQuery(pagesQuery(spaceId, archived));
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

export interface ImportPages {
  file: File;
  /** The page below which the new ones come. */
  parentId?: string;
  /** The title of a new page that holds them. */
  newPage?: string;
}

/** Makes pages from a ZIP of Markdown files. The preview is the same request, and nothing is kept. */
export function useImportPages(spaceId: string, { preview }: { preview: boolean }) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ file, parentId, newPage }: ImportPages) =>
      api.upload<WikiImport>(`/spaces/${spaceId}/import`, file, {
        ...(parentId && { parent_id: parentId }),
        ...(newPage && { new_page: newPage }),
        ...(preview && { dry_run: "true" }),
      }),
    meta: { silent: true },
    onSuccess: () => (preview ? undefined : refreshPages(queryClient)),
  });
}

export function useUpdatePage(
  id: string,
  options: { silent?: boolean; background?: boolean } = {},
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: PageInput) =>
      completed<PageInput, Page>(
        { kind: "page", id, change: input },
        (filled) => api.patch<Page>(`/pages/${id}`, { ...input, ...filled }),
        { background: options.background },
      ),
    meta: { silent: options.silent, background: options.background },
    onSuccess: (page) => {
      queryClient.setQueryData(keys.page(id), page);
      if (options.background) {
        void refreshPages(queryClient);
        return;
      }
      return refreshPages(queryClient);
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
        kind: source.kind,
        body: source.body,
        template_id: source.kind === "html" ? undefined : (source.template_id ?? undefined),
        icon: source.icon,
        // A published page can be incomplete. Its copy then starts as a draft.
        state: source.state === "draft" ? "draft" : undefined,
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
    mutationFn: (revision?: number) => {
      let version: PageInput = {};
      const load = async () => {
        const { title, body } = await api.get<Revision>(`/pages/${id}/revisions/${revision}`);
        version = { title, body };
        return { kind: "page" as const, id, change: version };
      };
      return completed<PageInput, Page>(load, (filled) => {
        // An old version that lacks something is saved as a new text.
        if (filled) return api.patch<Page>(`/pages/${id}`, { ...version, ...filled });
        return api.post<Page>(
          `/pages/${id}/restore`,
          revision === undefined ? undefined : { revision },
        );
      });
    },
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
  return useOptimisticMutation<boolean>({
    scope: `page-watch:${id}`,
    filters: [{ queryKey: keys.page(id), exact: true }],
    mutationFn: (watch) =>
      watch ? api.put(`/pages/${id}/watch`) : api.delete(`/pages/${id}/watch`),
    fields: (watching, draft) => {
      draft.set<Page>(keys.page(id), { watching });
    },
    invalidate: [keys.page(id)],
  });
}

/** Says that the version on screen is right. Refused when somebody has saved another one since. */
export function useConfirmPage(id: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (revision: number) => api.put<Page>(`/pages/${id}/confirmation`, { revision }),
    // Whoever asks says why it was refused, which is more than the general text for that code.
    meta: { silent: true },
    onSuccess: (page) => queryClient.setQueryData(keys.page(id), page),
    onSettled: () => refreshPages(queryClient),
  });
}

/** Takes the confirmation back, whoever gave it. */
export function useUnconfirmPage(id: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.delete(`/pages/${id}/confirmation`),
    onSettled: () => refreshPages(queryClient),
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

export function useTemplates(workspaceId: string) {
  return useQuery({
    queryKey: keys.templates(workspaceId),
    queryFn: ({ signal }) =>
      api.get<Template[]>(`/workspaces/${workspaceId}/templates`, undefined, signal),
  });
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
