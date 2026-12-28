import { queryOptions, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import { pickDefined, useOptimisticMutation } from "./optimistic";
import type {
  CodeChange,
  ConnectRepo,
  GitAccount,
  GitAppForm,
  GitRepoChoice,
  ProjectRepo,
  ProjectRepoAddress,
  ReleaseCode,
  ReleaseFormLink,
  RepoChange,
  RepoPreview,
} from "./types";
import { useAction } from "./use-action";

/** Only people who manage the workspace see its accounts. */
export function useGitAccounts(workspaceId: string, enabled = true) {
  return useQuery({
    queryKey: keys.gitAccounts(workspaceId),
    queryFn: ({ signal }) =>
      api.get<GitAccount[]>(`/workspaces/${workspaceId}/git-accounts`, undefined, signal),
    enabled,
  });
}

/** What the account can read. The server asks GitHub each time. */
export function useGitRepoChoices(workspaceId: string, accountId: string | undefined) {
  return useQuery({
    queryKey: keys.gitRepoChoices(workspaceId, accountId ?? ""),
    queryFn: ({ signal }) =>
      api.get<GitRepoChoice[]>(`/git-accounts/${accountId}/repos`, undefined, signal),
    enabled: accountId !== undefined,
    // GitHub may have been changed in the other tab.
    staleTime: 0,
    retry: false,
  });
}

/** The answer is a form that the browser has to send to GitHub. */
export function useStartGitApp(workspaceId: string) {
  return useAction((organization: string) =>
    api.post<GitAppForm>(`/workspaces/${workspaceId}/git-accounts/app`, { organization }),
  );
}

/** The address of the form for a token, with its rights filled in. */
export function useGitTokenForm(workspaceId: string) {
  return useQuery({
    queryKey: [...keys.gitAccounts(workspaceId), "token-form"],
    queryFn: ({ signal }) =>
      api.get<{ url: string }>(`/workspaces/${workspaceId}/git-accounts/token`, undefined, signal),
    staleTime: Number.POSITIVE_INFINITY,
  });
}

export function useAddGitToken(workspaceId: string) {
  return useAction(
    (token: string) =>
      api.post<GitAccount>(`/workspaces/${workspaceId}/git-accounts/token`, { token }),
    [keys.gitAccounts(workspaceId), ["project"]],
  );
}

export function useRemoveGitAccount(workspaceId: string) {
  return useAction(
    (id: string) => api.delete(`/git-accounts/${id}`),
    [keys.gitAccounts(workspaceId), ["project"]],
  );
}

/** While the first look or the past is under way, the numbers change every few seconds. */
const busyEvery = 3_000;
const quietEvery = 60_000;

const isUnderWay = (past: ProjectRepo["past"]) => past === "waiting" || past === "running";

const isWorking = (repo: ProjectRepo) =>
  repo.state === "ok" &&
  repo.account_state === "ok" &&
  repo.failing_since === null &&
  (repo.read_at === null || isUnderWay(repo.past) || isUnderWay(repo.issues_past));

export function projectReposQuery(projectId: string) {
  return queryOptions({
    queryKey: keys.projectRepos(projectId),
    queryFn: ({ signal }) =>
      api.get<ProjectRepo[]>(`/projects/${projectId}/repos`, undefined, signal),
  });
}

export function useProjectRepos(projectId: string) {
  return useQuery({
    ...projectReposQuery(projectId),
    refetchInterval: ({ state }) => (state.data?.some(isWorking) ? busyEvery : quietEvery),
  });
}

/**
 * The repository that the releases of a project come from. Undefined while that is not known, and
 * null where there is none. Its state is of no interest here, so nothing asks again and again.
 */
export function useReleaseRepo(projectId: string): ProjectRepo | null | undefined {
  const repos = useQuery(projectReposQuery(projectId));
  if (repos.data) return repos.data.find((repo) => repo.follows_releases) ?? null;
  // Without an answer the screens are as they are without a repository, also while it is asked for
  // again. That makes it pending once more, and whoever waited for it would begin from the start.
  return repos.isFetched ? null : undefined;
}

export function useRepoPreview(projectId: string, repo: ConnectRepo | null) {
  return useQuery({
    queryKey: [...keys.projectRepos(projectId), "preview", repo?.account_id, repo?.external_id],
    queryFn: () => api.post<RepoPreview>(`/projects/${projectId}/repos/preview`, repo),
    enabled: repo !== null,
    staleTime: 0,
    retry: false,
  });
}

export function useConnectRepo(workspaceId: string, projectId: string) {
  return useAction(
    (input: ConnectRepo) => api.post<ProjectRepo>(`/projects/${projectId}/repos`, input),
    [keys.projectRepos(projectId), keys.gitAccounts(workspaceId)],
  );
}

const repoSwitchFields = ["follows_releases", "follows_issues"] as const;

/** The switches show their new state at once. */
export function useUpdateRepo(projectId: string) {
  return useOptimisticMutation<RepoChange & { id: string }, ProjectRepo>({
    scope: `project-repos:${projectId}`,
    filters: [{ queryKey: keys.projectRepos(projectId), exact: true }],
    mutationFn: ({ id, ...change }) => api.patch<ProjectRepo>(`/project-repos/${id}`, change),
    patch: ({ id, ...change }) => {
      const switches = pickDefined(change, repoSwitchFields);
      if (!switches) return undefined;
      return (queryClient) => {
        queryClient.setQueryData<ProjectRepo[]>(keys.projectRepos(projectId), (repos) =>
          repos?.map((repo) => (repo.id === id ? { ...repo, ...switches } : repo)),
        );
      };
    },
    applyAnswer: (queryClient, saved) => {
      queryClient.setQueryData<ProjectRepo[]>(keys.projectRepos(projectId), (repos) =>
        repos?.map((repo) => (repo.id === saved.id ? saved : repo)),
      );
    },
    invalidate: [keys.projectRepos(projectId)],
  });
}

const lookEvery = 1_500;
const looks = 14;

/** Has the server ask GitHub now. It is done when the answer is there, or after 21 seconds:
 * the server waits up to 10 between two looks and up to 10 for its next round. */
export function useReadRepo(projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (before: ProjectRepo) => {
      await api.post(`/project-repos/${before.id}/read`);
      for (let look = 0; look < looks; look++) {
        await new Promise((resolve) => setTimeout(resolve, lookEvery));
        const repos = await queryClient.fetchQuery({
          ...projectReposQuery(projectId),
          staleTime: 0,
        });
        const now = repos.find((repo) => repo.id === before.id);
        if (now?.read_at !== before.read_at || now?.last_error !== before.last_error) return;
      }
    },
  });
}

export function useDisconnectRepo(workspaceId: string, projectId: string) {
  return useAction(
    (id: string) => api.delete(`/project-repos/${id}`),
    [keys.projectRepos(projectId), keys.gitAccounts(workspaceId)],
  );
}

export function useProjectRepoAddresses(projectId: string) {
  return useQuery({
    queryKey: keys.projectRepoAddresses(projectId),
    queryFn: ({ signal }) =>
      api.get<ProjectRepoAddress[]>(`/projects/${projectId}/repo-addresses`, undefined, signal),
  });
}

export function useAddProjectRepoAddress(projectId: string) {
  return useAction(
    (address: string) =>
      api.post<ProjectRepoAddress>(`/projects/${projectId}/repo-addresses`, { address }),
    [keys.projectRepoAddresses(projectId)],
  );
}

export function useDeleteProjectRepoAddress(projectId: string) {
  return useAction(
    (addressId: string) => api.delete<void>(`/projects/${projectId}/repo-addresses/${addressId}`),
    [keys.projectRepoAddresses(projectId)],
  );
}

// Code

/** Without a release it is what was merged since the last one. It goes out with the next. */
export function releaseCodeQuery(projectId: string, releaseId?: string) {
  const path = releaseId ? `/releases/${releaseId}/code` : `/projects/${projectId}/code`;
  return queryOptions({
    queryKey: keys.code(projectId, releaseId),
    queryFn: ({ signal }) => api.get<ReleaseCode>(path, undefined, signal),
  });
}

export function useReleaseCode(projectId: string, releaseId: string | undefined, enabled = true) {
  return useQuery({
    ...releaseCodeQuery(projectId, releaseId),
    enabled,
    // The list of versions waits for it, and then its parts ask too. They show the failure of the
    // first time, and only the person asks again.
    retryOnMount: false,
  });
}

/** Says by hand which issue a pull request or commit belongs to. issue is an ID or a key. */
export function useLinkChange() {
  return useLinking(({ change, issue }) =>
    api.post<CodeChange>(`/changes/${change}/issues/${encodeURIComponent(issue)}`),
  );
}

/** The link does not come back by itself, whatever the code names. */
export function useUnlinkChange() {
  return useLinking(({ change, issue }) =>
    api.delete(`/changes/${change}/issues/${encodeURIComponent(issue)}`),
  );
}

/** It changes what the issue shows in lists too, such as the state of its pull request. */
function useLinking(mutationFn: (link: { change: string; issue: string }) => Promise<unknown>) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn,
    onSuccess: () =>
      Promise.all(
        [["project"], ["issues"], ["issue"]].map((queryKey) =>
          queryClient.invalidateQueries({ queryKey }),
        ),
      ),
  });
}

/** GitHub's form for a planned release, filled in as it is now. Kura itself writes nothing there. */
export function useReleaseForm(id: string) {
  return useQuery({
    queryKey: keys.releaseForm(id),
    queryFn: ({ signal }) =>
      api.get<ReleaseFormLink>(`/releases/${id}/github-form`, undefined, signal),
    staleTime: 0,
    gcTime: 0,
    retry: false,
  });
}
