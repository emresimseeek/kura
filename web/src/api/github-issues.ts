import {
  infiniteQueryOptions,
  type QueryClient,
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "./client";
import { projectReposQuery } from "./git";
import { keys } from "./keys";
import { atHand } from "./query-client";
import type {
  GitAccept,
  GitBox,
  GitBoxIssue,
  GitHubText,
  GitHubTextChoice,
  GitIssueChoice,
  GitIssuePreview,
  IssueDetail,
  ProjectRepo,
} from "./types";
import { useAction } from "./use-action";

// Taking over

/** The server asks GitHub for it, so the answer is kept for as long as the dialog is open. */
export function useIssuesPreview(repoId: string, choice: GitIssueChoice) {
  return useQuery({
    queryKey: keys.issuesPreview(repoId, choice),
    queryFn: () => api.post<GitIssuePreview>(`/project-repos/${repoId}/issues/preview`, choice),
    staleTime: Number.POSITIVE_INFINITY,
    gcTime: 0,
    retry: false,
  });
}

export function useTakeIssues(projectId: string) {
  return useAction(
    ({ id, ...choice }: GitIssueChoice & { id: string }) =>
      api.post<ProjectRepo>(`/project-repos/${id}/issues`, choice),
    // Labels may be made for them.
    [keys.projectRepos(projectId), ["workspace"]],
  );
}

// The box

export type BoxPlace = GitBoxIssue["place"];

const boxPage = 25;

export function githubBoxQuery(projectId: string, state: BoxPlace) {
  return infiniteQueryOptions({
    queryKey: [...keys.githubBox(projectId), state],
    queryFn: ({ pageParam, signal }) =>
      api.get<GitBox>(
        `/projects/${projectId}/github-issues`,
        { state, limit: boxPage, offset: pageParam || undefined },
        signal,
      ),
    initialPageParam: 0,
    getNextPageParam: (last, pages) => {
      const loaded = pages.reduce((sum, page) => sum + page.issues.length, 0);
      return last.issues.length > 0 && loaded < last.total ? loaded : undefined;
    },
  });
}

export function useGitHubBox(projectId: string, state: BoxPlace) {
  return useInfiniteQuery(githubBoxQuery(projectId, state));
}

/** What waits in a project. Asked for only where a repository gives its issues to it. */
export function useWaitingCounts(projectId: string, canWrite: boolean) {
  const repos = useQuery({ ...projectReposQuery(projectId), enabled: canWrite });
  const follows = repos.data?.some((repo) => repo.follows_issues) ?? false;
  const box = useInfiniteQuery({
    ...githubBoxQuery(projectId, "waiting"),
    enabled: canWrite && follows,
  });
  const first = box.data?.pages[0];
  if (!canWrite || !follows || !first) return { issues: 0, later: 0 };
  return { issues: first.total, later: first.later.length };
}

/** What waits is known before the screens show it, so that nothing comes in above their lists. */
export async function loadWaiting(client: QueryClient, projectId: string) {
  const repos = await atHand(client, projectReposQuery(projectId));
  if (!repos.some((repo) => repo.follows_issues)) return;
  await client.prefetchInfiniteQuery(githubBoxQuery(projectId, "waiting"));
}

/**
 * A decision about something that waits. Also after a failure the box is loaded again: somebody else
 * may have been faster, or the author changed the text.
 */
function useDecision<Input, Result>(
  projectId: string,
  mutationFn: (input: Input) => Promise<Result>,
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn,
    onSettled: () =>
      Promise.all(
        [keys.githubBox(projectId), ["github-text"], ["issue"], ["issues"], ["workspace"]].map(
          (queryKey) => queryClient.invalidateQueries({ queryKey }),
        ),
      ),
    meta: { silent: true },
  });
}

export function useAcceptGitHubIssue(projectId: string) {
  return useDecision(projectId, ({ id, ...input }: GitAccept & { id: string }) =>
    api.post<IssueDetail>(`/github-issues/${id}/accept`, input),
  );
}

export function useDeclineGitHubIssue(projectId: string) {
  return useDecision(projectId, (id: string) => api.post(`/github-issues/${id}/decline`));
}

/** issue is an ID or a key. */
export function useDuplicateGitHubIssue(projectId: string) {
  return useDecision(projectId, ({ id, issue }: { id: string; issue: string }) =>
    api.post(`/github-issues/${id}/duplicate`, { issue }),
  );
}

export function useDecideGitHubComment(projectId: string) {
  return useDecision(
    projectId,
    ({ id, revision, accept }: { id: string; revision: number; accept: boolean }) =>
      accept
        ? api.post(`/github-comments/${id}/accept`, { revision })
        : api.post(`/github-comments/${id}/decline`),
  );
}

// The issue here

export function useGitHubText(issueId: string, enabled = true) {
  return useQuery({
    queryKey: keys.githubText(issueId),
    queryFn: ({ signal }) => api.get<GitHubText>(`/issues/${issueId}/github`, undefined, signal),
    enabled,
  });
}

/** Takes the title or the text of GitHub, or with neither keeps what is here. */
export function useTakeGitHubText(projectId: string, issueId: string) {
  return useDecision(projectId, (choice: GitHubTextChoice) =>
    api.post<IssueDetail>(`/issues/${issueId}/github/text`, choice),
  );
}

/** From then on nothing of GitHub changes the issue. */
export function useUnfollowGitHub(projectId: string) {
  return useDecision(projectId, (issueId: string) => api.delete(`/issues/${issueId}/github`));
}
