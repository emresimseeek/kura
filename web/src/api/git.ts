import {
  type QueryKey,
  queryOptions,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type {
  CodeChange,
  ConnectRepo,
  GitAccount,
  GitAppForm,
  GitRepoChoice,
  ProjectRepo,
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

const isWorking = (repo: ProjectRepo) =>
  repo.state === "ok" &&
  repo.account_state === "ok" &&
  repo.failing_since === null &&
  (repo.read_at === null || repo.past === "waiting" || repo.past === "running");

function projectReposQuery(projectId: string) {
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

/** The switches show their new state at once. */
export function useUpdateRepo(projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, ...change }: RepoChange & { id: string }) =>
      api.patch<ProjectRepo>(`/project-repos/${id}`, change),
    onSuccess: (saved) =>
      queryClient.setQueryData<ProjectRepo[]>(keys.projectRepos(projectId), (repos) =>
        repos?.map((repo) => (repo.id === saved.id ? saved : repo)),
      ),
    onSettled: () => queryClient.invalidateQueries({ queryKey: keys.projectRepos(projectId) }),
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

// Code

/** What was merged since the last release. It goes out with the next one. */
export function useProjectCode(projectId: string, enabled = true) {
  return useQuery({
    queryKey: keys.code(projectId),
    queryFn: ({ signal }) => api.get<ReleaseCode>(`/projects/${projectId}/code`, undefined, signal),
    enabled,
  });
}

export function useReleaseCode(projectId: string, releaseId: string, enabled = true) {
  return useQuery({
    queryKey: keys.code(projectId, releaseId),
    queryFn: ({ signal }) => api.get<ReleaseCode>(`/releases/${releaseId}/code`, undefined, signal),
    enabled,
  });
}

/** Both change what an issue shows. issue is an ID or a key. */
const linked = (projectId: string): QueryKey[] => [["project", projectId, "code"], ["issue"]];

export function useLinkChange(projectId: string) {
  return useAction(
    ({ change, issue }: { change: string; issue: string }) =>
      api.post<CodeChange>(`/changes/${change}/issues/${encodeURIComponent(issue)}`),
    linked(projectId),
  );
}

/** The link does not come back by itself, whatever the code names. */
export function useUnlinkChange(projectId: string) {
  return useAction(
    ({ change, issue }: { change: string; issue: string }) =>
      api.delete(`/changes/${change}/issues/${encodeURIComponent(issue)}`),
    linked(projectId),
  );
}

/** The address of GitHub's form for a planned release, filled in. Kura itself writes nothing there. */
export function useReleaseForm() {
  return useAction((releaseId: string) =>
    api.get<ReleaseFormLink>(`/releases/${releaseId}/github-form`),
  );
}
