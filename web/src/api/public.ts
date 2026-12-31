import { infiniteQueryOptions, queryOptions, useQuery } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type {
  PublicIssue,
  PublicIssueDetail,
  PublicIssueList,
  PublicPageTree,
  PublicProject,
  PublicReleaseDetail,
  PublicReleaseList,
  PublicWikiPage,
} from "./types";

// These work without a session, apart from the previews below.

export function usePublicProject(id: string) {
  return useQuery({
    queryKey: keys.publicProject(id),
    queryFn: ({ signal }) => api.get<PublicProject>(`/public/projects/${id}`, undefined, signal),
  });
}

/** The most issues the server gives at once. */
const pageSize = 200;

/** Every issue of a public project, in the order of the board. */
export function usePublicIssues(projectId: string) {
  return useQuery({
    queryKey: keys.publicIssues(projectId),
    queryFn: async ({ signal }) => {
      const issues = new Map<string, PublicIssue>();
      for (let offset = 0; ; offset += pageSize) {
        const { items, total } = await api.get<PublicIssueList>(
          `/public/projects/${projectId}/issues`,
          { limit: pageSize, offset },
          signal,
        );
        // An issue that moves between two requests can come twice.
        for (const issue of items) issues.set(issue.id, issue);
        if (items.length < pageSize || offset + pageSize >= total) return [...issues.values()];
      }
    },
  });
}

/** Takes the ID or the key of an issue. */
export function usePublicIssue(projectId: string, ref: string) {
  return useQuery({
    queryKey: keys.publicIssue(projectId, ref),
    queryFn: ({ signal }) =>
      api.get<PublicIssueDetail>(
        `/public/projects/${projectId}/issues/${encodeURIComponent(ref)}`,
        undefined,
        signal,
      ),
    enabled: ref !== "",
  });
}

// The wiki and the release notes come from two places: the public routes that a visitor asks, and
// for a manager the preview routes, which answer the same while the switch is still off. A preview
// is asked anew each time, so that it shows what was just changed.

const fresh = (preview: boolean) => (preview ? { staleTime: 0 } : {});

/** A preview of the switch of one page, rather than of the whole wiki. */
export interface PreviewMark {
  with_page: string;
  with_children?: boolean;
}

const markKey = (mark?: PreviewMark) =>
  mark ? `${mark.with_page}:${mark.with_children === true}` : "";

const markQuery = (mark?: PreviewMark) =>
  mark && { with_page: mark.with_page, with_children: mark.with_children || undefined };

export function publicPagesQuery(spaceId: string, preview: boolean, mark?: PreviewMark) {
  return queryOptions({
    queryKey: keys.publicPages(spaceId, preview, markKey(mark)),
    queryFn: ({ signal }) =>
      api.get<PublicPageTree>(
        preview ? `/spaces/${spaceId}/public-preview` : `/public/spaces/${spaceId}/pages`,
        markQuery(mark),
        signal,
      ),
    ...fresh(preview),
  });
}

export function publicPageQuery(
  spaceId: string,
  pageId: string,
  preview: boolean,
  mark?: PreviewMark,
) {
  const tree = preview ? `/spaces/${spaceId}/public-preview` : `/public/spaces/${spaceId}`;
  return queryOptions({
    queryKey: keys.publicPage(spaceId, pageId, preview, markKey(mark)),
    queryFn: ({ signal }) =>
      api.get<PublicWikiPage>(`${tree}/pages/${pageId}`, markQuery(mark), signal),
    ...fresh(preview),
  });
}

/** How many versions a list of release notes asks for at once. */
export const releasesAtOnce = 20;

export function publicReleasesQuery(projectId: string, preview: boolean) {
  return infiniteQueryOptions({
    queryKey: keys.publicReleases(projectId, preview),
    queryFn: ({ pageParam, signal }) =>
      api.get<PublicReleaseList>(
        preview
          ? `/projects/${projectId}/public-releases-preview`
          : `/public/projects/${projectId}/releases`,
        { limit: releasesAtOnce, offset: pageParam },
        signal,
      ),
    initialPageParam: 0,
    getNextPageParam: (last, pages) => {
      const read = pages.reduce((sum, page) => sum + page.items.length, 0);
      return last.items.length > 0 && read < last.total ? read : undefined;
    },
    ...fresh(preview),
  });
}

export function publicReleaseQuery(projectId: string, releaseId: string) {
  return queryOptions({
    queryKey: keys.publicRelease(projectId, releaseId),
    queryFn: ({ signal }) =>
      api.get<PublicReleaseDetail>(
        `/public/projects/${projectId}/releases/${releaseId}`,
        undefined,
        signal,
      ),
  });
}
