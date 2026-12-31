import {
  type QueryClient,
  queryOptions,
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { maxStepSeq, mergeSteps } from "@/features/agents/logic";
import { api, isApiError } from "./client";
import { keys } from "./keys";
import { useOptimisticMutation } from "./optimistic";
import { patchQueryData } from "./query-client";
import type {
  AcceptedProposal,
  AcceptProposalInput,
  AgentBuild,
  AgentJob,
  AgentProposal,
  AgentSetup,
  AgentSetupInput,
  BrainChange,
  BrainCore,
  BrainCoreInput,
  BrainNoteDetail,
  BrainNoteInput,
  BrainNoteUpdateInput,
  BrainPin,
  BrainPinInput,
  BrainView,
  IssueDetail,
  JobStep,
  JobSummary,
  JobsPage,
  ProjectEnvVar,
  ProjectLeakAllow,
  ProjectTalk,
  ProjectTeamSummary,
  QuickTeamAgentInput,
  QuickTeamAgentResult,
  Runner,
  RunnerInput,
  RunnerWorktreeAction,
  StoredFile,
  TalkMessage,
  TeamNode,
  TeamNodeInput,
  TeamNodePatch,
} from "./types";

export interface RunnerCode {
  code: string;
  command: string;
  expires_at: number;
}

/** Updates every cached view referencing a job without reloading issue or project lists. */
export function patchJobInCache(queryClient: QueryClient, job: AgentJob) {
  queryClient.setQueryData<AgentJob>(keys.job(job.id), job);

  if (job.issue_id) {
    patchQueryData<AgentJob[]>(queryClient, keys.issueJobs(job.issue_id), (old) => {
      if (!old) return old;
      const idx = old.findIndex((item) => item.id === job.id);
      if (idx === -1) return [job, ...old];
      const next = old.slice();
      next[idx] = job;
      return next;
    });
    for (const query of queryClient.getQueryCache().findAll({ queryKey: ["issue"] })) {
      const data = query.state.data as IssueDetail | undefined;
      if (!data || data.id !== job.issue_id) continue;
      if (!data.job || data.job.id === job.id || job.created_at >= data.job.created_at) {
        patchQueryData<IssueDetail>(queryClient, query.queryKey, { ...data, job });
      }
    }
  }

  if (job.talk_id) {
    patchQueryData<ProjectTalk[]>(queryClient, keys.projectTalks(job.project_id), (old) => {
      if (!old) return old;
      let changed = false;
      const next = old.map((talk) => {
        if (talk.id !== job.talk_id) return talk;
        if (!talk.job || talk.job.id === job.id || job.created_at >= talk.job.created_at) {
          changed = true;
          return { ...talk, job, updated_at: Math.max(talk.updated_at, job.created_at) };
        }
        return talk;
      });
      return changed ? next : old;
    });
    if (job.agent_id) {
      patchQueryData<ProjectTalk>(
        queryClient,
        keys.projectTalk(job.project_id, job.agent_id),
        (old) => {
          if (!old || old.id !== job.talk_id) return old;
          if (!old.job || old.job.id === job.id || job.created_at >= old.job.created_at) {
            return { ...old, job, updated_at: Math.max(old.updated_at, job.created_at) };
          }
          return old;
        },
      );
      patchQueryData<AgentJob[]>(
        queryClient,
        keys.projectTalkJobs(job.project_id, job.agent_id),
        (old) => {
          if (!old) return old;
          const idx = old.findIndex((item) => item.id === job.id);
          if (idx === -1) return [job, ...old];
          const next = old.slice();
          next[idx] = job;
          return next;
        },
      );
    }
  }
}

const jobStepsPageSize = 200;

async function fetchJobStepsAfter(
  jobId: string,
  after: number,
  signal?: AbortSignal,
): Promise<JobStep[]> {
  const collected: JobStep[] = [];
  let cursor = after;
  for (;;) {
    const page = await api.get<JobStep[]>(`/jobs/${jobId}/steps`, { after: cursor }, signal);
    if (page.length === 0) break;
    collected.push(...page);
    if (page.length < jobStepsPageSize) break;
    const next = maxStepSeq(page);
    if (next <= cursor) break;
    cursor = next;
  }
  return collected;
}

/** Fetches only steps newer than what is already cached for the job and merges them in place. */
export async function fetchNewJobSteps(
  queryClient: QueryClient,
  jobId: string,
  incomingSeq?: number,
) {
  const key = keys.jobSteps(jobId);
  const existing = queryClient.getQueryData<JobStep[]>(key);
  if (!existing) return;
  const after = maxStepSeq(existing);
  if (incomingSeq !== undefined && incomingSeq <= after) return;
  const added = await fetchJobStepsAfter(jobId, after);
  if (added.length === 0) return;
  patchQueryData<JobStep[]>(queryClient, key, (current) => mergeSteps(current ?? [], added));
}

// Runners

export const runnersQuery = queryOptions({
  queryKey: keys.runners,
  queryFn: ({ signal }) => api.get<Runner[]>("/runners", undefined, signal),
});

export function useRunners(enabled = true) {
  return useQuery({ ...runnersQuery, enabled });
}

export function useCreateRunnerCode() {
  return useMutation({
    mutationFn: () => api.post<RunnerCode>("/runners/code"),
    meta: { silent: true },
  });
}

export function useUpdateRunner() {
  return useOptimisticMutation<{ id: string; input: RunnerInput }, Runner>({
    scope: "runners",
    filters: [{ queryKey: keys.runners, exact: true }],
    mutationFn: ({ id, input }) => api.patch<Runner>(`/runners/${id}`, input),
    fields: ({ id, input }, draft) => {
      if (!input.quiet_hours) return;
      draft.setItem<Runner>(keys.runners, id, { quiet_hours: input.quiet_hours });
    },
    applyAnswer: (queryClient, updated, { input }) => {
      const quietOnly =
        input.quiet_hours !== undefined &&
        Object.entries(input).every(([key, value]) => key === "quiet_hours" || value === undefined);
      queryClient.setQueryData<Runner[]>(keys.runners, (old) =>
        old?.map((r) =>
          r.id === updated.id
            ? quietOnly
              ? { ...r, quiet_hours: updated.quiet_hours }
              : updated
            : r,
        ),
      );
    },
    invalidate: [keys.runners],
  });
}

export function useCleanRunner() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.post<Runner>(`/runners/${id}/clean`),
    onSuccess: (updated) => {
      queryClient.setQueryData<Runner[]>(keys.runners, (old) =>
        old ? old.map((r) => (r.id === updated.id ? updated : r)) : [updated],
      );
    },
    meta: { silent: true },
  });
}

export function useCheckRunner() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.post<Runner>(`/runners/${id}/check`),
    onSuccess: (updated) => {
      queryClient.setQueryData<Runner[]>(keys.runners, (old) =>
        old ? old.map((r) => (r.id === updated.id ? updated : r)) : [updated],
      );
    },
    meta: { silent: true },
  });
}

export function useDeleteRunner() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.delete(`/runners/${id}`),
    onSuccess: (_data, id) => {
      queryClient.setQueryData<Runner[]>(keys.runners, (old) =>
        old ? old.filter((r) => r.id !== id) : old,
      );
      return queryClient.invalidateQueries({ queryKey: keys.runners });
    },
  });
}

// Builds and dummy environment

export function runnerBuildsQuery(runnerId: string) {
  return queryOptions({
    queryKey: keys.runnerBuilds(runnerId),
    queryFn: ({ signal }) =>
      api.get<AgentBuild[]>(`/runners/${runnerId}/builds`, undefined, signal),
  });
}

export function useRunnerBuilds(runnerId: string | undefined, enabled = true) {
  return useQuery({ ...runnerBuildsQuery(runnerId ?? ""), enabled: Boolean(runnerId) && enabled });
}

export function projectBuildsQuery(projectId: string) {
  return queryOptions({
    queryKey: keys.projectBuilds(projectId),
    queryFn: ({ signal }) =>
      api.get<AgentBuild[]>(`/projects/${projectId}/builds`, undefined, signal),
  });
}

export function useProjectBuilds(projectId: string | undefined, enabled = true) {
  return useQuery({
    ...projectBuildsQuery(projectId ?? ""),
    enabled: Boolean(projectId) && enabled,
  });
}

export function useOrderProjectBuilds(projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (taskIds: string[]) =>
      api.put<string[]>(`/projects/${projectId}/builds/order`, { task_ids: taskIds }),
    onSuccess: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.projectBuilds(projectId), exact: true }),
        queryClient.invalidateQueries({ queryKey: keys.runnerBuildsAll }),
      ]),
  });
}

export function useRunnerWorktreeActions(runnerId: string | undefined, enabled = true) {
  return useQuery({
    queryKey: keys.runnerWorktreeActions(runnerId ?? ""),
    queryFn: ({ signal }) =>
      api.get<RunnerWorktreeAction[]>(`/runners/${runnerId}/worktrees/actions`, undefined, signal),
    enabled: Boolean(runnerId) && enabled,
  });
}

export function useDiscardRunnerWorktree(runnerId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({
      issueKey,
      confirmIssueKey,
      confirmCommits,
      branch,
    }: {
      issueKey: string;
      confirmIssueKey: string;
      confirmCommits: number;
      branch?: string;
    }) =>
      api.post<RunnerWorktreeAction>(
        `/runners/${runnerId}/worktrees/${encodeURIComponent(issueKey)}/discard`,
        {
          confirm_issue_key: confirmIssueKey,
          confirm_commits: confirmCommits,
          ...(branch ? { branch } : {}),
        },
      ),
    onSuccess: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.runnerWorktreeActions(runnerId) }),
        queryClient.invalidateQueries({ queryKey: keys.runners }),
      ]),
    meta: { silent: true },
  });
}

export function usePushRunnerWorktree(runnerId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ issueKey, branch }: { issueKey: string; branch?: string }) =>
      api.post<RunnerWorktreeAction>(
        `/runners/${runnerId}/worktrees/${encodeURIComponent(issueKey)}/push`,
        branch ? { branch } : {},
      ),
    onSuccess: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.runnerWorktreeActions(runnerId) }),
        queryClient.invalidateQueries({ queryKey: keys.runners }),
      ]),
    meta: { silent: true },
  });
}

export function useProjectLeakAllows(projectId: string | undefined, enabled = true) {
  return useQuery({
    queryKey: keys.projectLeakAllows(projectId ?? ""),
    queryFn: ({ signal }) =>
      api.get<ProjectLeakAllow[]>(`/projects/${projectId}/leak-allows`, undefined, signal),
    enabled: Boolean(projectId) && enabled,
  });
}

export function useAddProjectLeakAllow(projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (pattern: string) =>
      api.post<ProjectLeakAllow>(`/projects/${projectId}/leak-allows`, { pattern }),
    onSuccess: (created) => {
      queryClient.setQueryData<ProjectLeakAllow[]>(keys.projectLeakAllows(projectId), (old) =>
        old ? [...old, created].sort((a, b) => a.pattern.localeCompare(b.pattern)) : [created],
      );
    },
    meta: { silent: true },
  });
}

export function useDeleteProjectLeakAllow(projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (allowId: string) =>
      api.delete<void>(`/projects/${projectId}/leak-allows/${allowId}`),
    onSuccess: (_data, allowId) => {
      queryClient.setQueryData<ProjectLeakAllow[]>(keys.projectLeakAllows(projectId), (old) =>
        old ? old.filter((item) => item.id !== allowId) : old,
      );
    },
    meta: { silent: true },
  });
}

export function useAgentJobs(agentId: string | undefined, state?: string, enabled = true) {
  return useInfiniteQuery({
    queryKey: keys.agentJobs(agentId ?? "", state),
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) =>
      api.get<JobsPage>(
        `/agents/${agentId}/jobs`,
        { ...(state ? { state } : {}), ...(pageParam ? { cursor: pageParam } : {}), limit: 25 },
        signal,
      ),
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    enabled: Boolean(agentId) && enabled,
  });
}

export function useProjectJobs(projectId: string | undefined, state?: string, enabled = true) {
  return useInfiniteQuery({
    queryKey: keys.projectJobs(projectId ?? "", state),
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) =>
      api.get<JobsPage>(
        `/projects/${projectId}/jobs`,
        { ...(state ? { state } : {}), ...(pageParam ? { cursor: pageParam } : {}), limit: 25 },
        signal,
      ),
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    enabled: Boolean(projectId) && enabled,
  });
}

export function projectEnvQuery(projectId: string) {
  return queryOptions({
    queryKey: keys.projectEnv(projectId),
    queryFn: ({ signal }) =>
      api.get<ProjectEnvVar[]>(`/projects/${projectId}/env`, undefined, signal),
  });
}

export function useProjectEnv(projectId: string | undefined, enabled = true) {
  return useQuery({
    ...projectEnvQuery(projectId ?? ""),
    enabled: Boolean(projectId) && enabled,
  });
}

export function useSetProjectEnv(projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ name, value }: { name: string; value: string }) =>
      api.put<ProjectEnvVar>(`/projects/${projectId}/env/${encodeURIComponent(name)}`, { value }),
    onSuccess: (saved) => {
      queryClient.setQueryData<ProjectEnvVar[]>(keys.projectEnv(projectId), (old) => {
        if (!old) return [saved];
        const idx = old.findIndex((item) => item.name === saved.name);
        if (idx === -1) return [...old, saved].sort((a, b) => a.name.localeCompare(b.name));
        const next = old.slice();
        next[idx] = saved;
        return next;
      });
    },
    meta: { silent: true },
  });
}

export function useDeleteProjectEnv(projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (name: string) =>
      api.delete<void>(`/projects/${projectId}/env/${encodeURIComponent(name)}`),
    onSuccess: (_data, name) => {
      queryClient.setQueryData<ProjectEnvVar[]>(keys.projectEnv(projectId), (old) =>
        old ? old.filter((item) => item.name !== name) : old,
      );
    },
    meta: { silent: true },
  });
}

// Agent setup

export function agentSetupQuery(agentId: string) {
  return queryOptions({
    queryKey: keys.agentSetup(agentId),
    queryFn: async ({ signal }) => {
      try {
        return await api.get<AgentSetup | null>(`/agents/${agentId}/setup`, undefined, signal);
      } catch (error) {
        if (isApiError(error, "forbidden")) return null;
        throw error;
      }
    },
  });
}

export function useAgentSetup(agentId: string | undefined, enabled = true) {
  return useQuery({
    ...agentSetupQuery(agentId ?? ""),
    enabled: Boolean(agentId) && enabled,
  });
}

export function useSaveAgentSetup(agentId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: AgentSetupInput) => api.put<AgentSetup>(`/agents/${agentId}/setup`, input),
    meta: { silent: true },
    onSuccess: (setup) => {
      queryClient.setQueryData(keys.agentSetup(agentId), setup);
      return queryClient.invalidateQueries({ queryKey: ["team"] });
    },
  });
}

// Jobs and steps

export function issueJobsQuery(issueId: string) {
  return queryOptions({
    queryKey: keys.issueJobs(issueId),
    queryFn: ({ signal }) => api.get<AgentJob[]>(`/issues/${issueId}/jobs`, undefined, signal),
  });
}

export function useIssueJobs(issueId: string | undefined, enabled = true) {
  return useQuery({
    ...issueJobsQuery(issueId ?? ""),
    enabled: Boolean(issueId) && enabled,
  });
}

export function jobQuery(jobId: string) {
  return queryOptions({
    queryKey: keys.job(jobId),
    queryFn: ({ signal }) => api.get<AgentJob>(`/jobs/${jobId}`, undefined, signal),
  });
}

export function useJob(jobId: string | undefined) {
  return useQuery({ ...jobQuery(jobId ?? ""), enabled: Boolean(jobId) });
}

export function jobStepsQuery(jobId: string) {
  return queryOptions({
    queryKey: keys.jobSteps(jobId),
    queryFn: async ({ client, signal }) => {
      const existing = client.getQueryData<JobStep[]>(keys.jobSteps(jobId)) ?? [];
      const after = maxStepSeq(existing);
      const added = await fetchJobStepsAfter(jobId, after, signal);
      return mergeSteps(existing, added);
    },
  });
}

export function useJobSteps(jobId: string | undefined, enabled = true) {
  return useQuery({
    ...jobStepsQuery(jobId ?? ""),
    enabled: Boolean(jobId) && enabled,
  });
}

export function jobSummaryQuery(jobId: string) {
  return queryOptions({
    queryKey: keys.jobSummary(jobId),
    queryFn: ({ signal }) => api.get<JobSummary>(`/jobs/${jobId}/summary`, undefined, signal),
  });
}

export function useJobSummary(jobId: string | undefined, enabled = true) {
  return useQuery({
    ...jobSummaryQuery(jobId ?? ""),
    enabled: Boolean(jobId) && enabled,
  });
}

export function useMessageJob() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: string }) =>
      api.post<AgentJob>(`/jobs/${id}/message`, { body }),
    onSuccess: (job, { id }) => {
      patchJobInCache(queryClient, job);
      const updates: Promise<unknown>[] = [];
      if (job.id === id) {
        updates.push(fetchNewJobSteps(queryClient, job.id).catch(() => undefined));
      }
      if (job.talk_id && job.agent_id) {
        updates.push(
          queryClient.invalidateQueries({
            queryKey: keys.projectTalkMessages(job.project_id, job.agent_id),
          }),
          queryClient.invalidateQueries({ queryKey: keys.projectTalks(job.project_id) }),
          queryClient.invalidateQueries({ queryKey: keys.projectTeam(job.project_id) }),
        );
      }
      return Promise.all(updates);
    },
  });
}

export function useStopJob() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.post<AgentJob>(`/jobs/${id}/stop`),
    onSuccess: (job) => patchJobInCache(queryClient, job),
  });
}

export function useRetryJob() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (arg: string | { id: string; fresh?: boolean }) => {
      const id = typeof arg === "string" ? arg : arg.id;
      const fresh = typeof arg === "string" ? false : Boolean(arg.fresh);
      return api.post<AgentJob>(`/jobs/${id}/retry`, fresh ? { fresh: true } : undefined);
    },
    onSuccess: (job) => {
      patchJobInCache(queryClient, job);
      const updates: Promise<unknown>[] = [
        queryClient.invalidateQueries({ queryKey: ["project-jobs", job.project_id] }),
      ];
      if (job.talk_id && job.agent_id) {
        updates.push(
          queryClient.invalidateQueries({
            queryKey: keys.projectTalkJobs(job.project_id, job.agent_id),
          }),
        );
      }
      if (job.issue_id) {
        updates.push(
          queryClient.invalidateQueries({ queryKey: keys.issueJobs(job.issue_id) }),
          queryClient.invalidateQueries({ queryKey: ["issue"] }),
        );
      }
      if (job.agent_id) {
        updates.push(queryClient.invalidateQueries({ queryKey: ["agent-jobs", job.agent_id] }));
      }
      return Promise.all(updates);
    },
  });
}

// Team

export function projectTeamsQuery(projectId: string) {
  return queryOptions({
    queryKey: keys.projectTeams(projectId),
    queryFn: ({ signal }) =>
      api.get<ProjectTeamSummary[]>(`/projects/${projectId}/teams`, undefined, signal),
  });
}

export function useProjectTeams(projectId: string | undefined) {
  return useQuery({ ...projectTeamsQuery(projectId ?? ""), enabled: Boolean(projectId) });
}

export function projectTeamQuery(projectId: string, of?: string) {
  return queryOptions({
    queryKey: keys.projectTeam(projectId, of),
    queryFn: ({ signal }) =>
      api.get<TeamNode[]>(`/projects/${projectId}/team`, of ? { of } : undefined, signal),
  });
}

export function useProjectTeam(projectId: string | undefined, of?: string) {
  return useQuery({ ...projectTeamQuery(projectId ?? "", of), enabled: Boolean(projectId) });
}

export function useCreateTeamNode(projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: TeamNodeInput) => api.post<TeamNode>(`/projects/${projectId}/team`, input),
    onSuccess: (created) => {
      queryClient.setQueryData<TeamNode[]>(keys.projectTeam(projectId), (old) =>
        old ? [...old, created] : [created],
      );
      return Promise.all([
        queryClient.invalidateQueries({ queryKey: ["team", projectId] }),
        queryClient.invalidateQueries({ queryKey: keys.projectTeams(projectId) }),
      ]);
    },
  });
}

export function useCreateQuickTeamAgent(projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: QuickTeamAgentInput) =>
      api.post<QuickTeamAgentResult>(`/projects/${projectId}/team/agents`, input),
    meta: { silent: true },
    onSuccess: (created) => {
      queryClient.setQueryData<TeamNode[]>(keys.projectTeam(projectId), (old) =>
        old ? [...old, created.node] : [created.node],
      );
      const updates: Promise<unknown>[] = [
        queryClient.invalidateQueries({ queryKey: ["team", projectId] }),
        queryClient.invalidateQueries({ queryKey: keys.projectTeams(projectId) }),
        queryClient.invalidateQueries({ queryKey: ["workspace"] }),
      ];
      if (created.project_changed.length > 0) {
        updates.push(
          queryClient.invalidateQueries({ queryKey: keys.project(projectId) }),
          queryClient.invalidateQueries({ queryKey: ["projects"] }),
        );
      }
      return Promise.all(updates);
    },
  });
}

export function useUpdateTeamNode(projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ nodeId, patch }: { nodeId: string; patch: TeamNodePatch }) =>
      api.patch<TeamNode>(`/projects/${projectId}/team/${nodeId}`, patch),
    onSuccess: (updated) => {
      queryClient.setQueryData<TeamNode[]>(keys.projectTeam(projectId), (old) =>
        old ? old.map((n) => (n.id === updated.id ? updated : n)) : [updated],
      );
      return Promise.all([
        queryClient.invalidateQueries({ queryKey: ["team", projectId] }),
        queryClient.invalidateQueries({ queryKey: keys.projectTeams(projectId) }),
      ]);
    },
  });
}

export function useDeleteTeamNode(projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (nodeId: string) => api.delete(`/projects/${projectId}/team/${nodeId}`),
    onSuccess: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: ["team", projectId] }),
        queryClient.invalidateQueries({ queryKey: keys.projectTeams(projectId) }),
      ]),
  });
}

// Talks

export function projectTalksQuery(projectId: string) {
  return queryOptions({
    queryKey: keys.projectTalks(projectId),
    queryFn: ({ signal }) =>
      api.get<ProjectTalk[]>(`/projects/${projectId}/talks`, undefined, signal),
  });
}

export function useProjectTalks(projectId: string | undefined, enabled = true) {
  return useQuery({
    ...projectTalksQuery(projectId ?? ""),
    enabled: Boolean(projectId) && enabled,
  });
}

export function useTalkJobs(
  projectId: string | undefined,
  agentId: string | undefined,
  enabled = true,
) {
  return useQuery({
    queryKey: keys.projectTalkJobs(projectId ?? "", agentId ?? ""),
    queryFn: ({ signal }) =>
      api.get<AgentJob[]>(`/projects/${projectId}/talks/${agentId}/jobs`, undefined, signal),
    enabled: Boolean(projectId) && Boolean(agentId) && enabled,
  });
}

export function useTalkMessages(projectId: string | undefined, agentId: string | undefined) {
  return useInfiniteQuery({
    queryKey: keys.projectTalkMessages(projectId ?? "", agentId ?? ""),
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) =>
      api.get<TalkMessage[]>(
        `/projects/${projectId}/talks/${agentId}/messages`,
        { before: pageParam, limit: 50 },
        signal,
      ),
    getNextPageParam: (lastPage) => (lastPage.length === 50 ? lastPage.at(-1)?.id : undefined),
    enabled: Boolean(projectId) && Boolean(agentId),
  });
}

export function usePostTalkMessage(projectId: string, agentId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: string) =>
      api.post<AgentJob>(`/projects/${projectId}/talks/${agentId}/messages`, { body }),
    onSuccess: (job) => {
      patchJobInCache(queryClient, job);
      return Promise.all([
        queryClient.invalidateQueries({
          queryKey: keys.projectTalkMessages(projectId, agentId),
        }),
        queryClient.invalidateQueries({
          queryKey: keys.projectTalkJobs(projectId, agentId),
        }),
        queryClient.invalidateQueries({ queryKey: keys.projectTalks(projectId) }),
        queryClient.invalidateQueries({ queryKey: keys.projectTeam(projectId) }),
      ]);
    },
  });
}

export function useMarkTalkRead(projectId: string, agentId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.post<void>(`/projects/${projectId}/talks/${agentId}/read`),
    meta: { silent: true, background: true },
    onSuccess: () => {
      patchQueryData<ProjectTalk[]>(queryClient, keys.projectTalks(projectId), (old) =>
        old?.map((talk) => (talk.agent_id === agentId ? { ...talk, unread: false } : talk)),
      );
      patchQueryData<ProjectTalk>(queryClient, keys.projectTalk(projectId, agentId), (old) =>
        old ? { ...old, unread: false } : old,
      );
    },
  });
}

/** Uploads a file in the workspace so a talk or job message can reference it by URL. */
export function useAttachWorkspaceFile(workspaceId: string) {
  const { mutateAsync } = useMutation({
    mutationFn: (file: File) => api.upload<StoredFile>(`/workspaces/${workspaceId}/files`, file),
  });
  return async (file: File) => {
    const uploaded = await mutateAsync(file);
    return { url: uploaded.url, name: uploaded.name, isImage: file.type.startsWith("image/") };
  };
}

// Proposals

export function projectProposalsQuery(projectId: string, state?: string) {
  return queryOptions({
    queryKey: keys.projectProposals(projectId, state),
    queryFn: ({ signal }) =>
      api.get<AgentProposal[]>(`/projects/${projectId}/proposals`, { state }, signal),
  });
}

export function useProjectProposals(projectId: string | undefined, state = "open", enabled = true) {
  return useQuery({
    ...projectProposalsQuery(projectId ?? "", state),
    enabled: Boolean(projectId) && enabled,
  });
}

export function useAcceptProposal(projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ proposalId, input }: { proposalId: string; input: AcceptProposalInput }) =>
      api.post<AcceptedProposal>(`/projects/${projectId}/proposals/${proposalId}/accept`, input),
    onSuccess: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: ["proposals", projectId] }),
        queryClient.invalidateQueries({ queryKey: ["team", projectId] }),
        queryClient.invalidateQueries({ queryKey: keys.projectTeams(projectId) }),
        queryClient.invalidateQueries({ queryKey: ["workspace"] }),
      ]),
  });
}

export function useRefuseProposal(projectId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (proposalId: string) =>
      api.post<AgentProposal>(`/projects/${projectId}/proposals/${proposalId}/refuse`),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["proposals", projectId] }),
  });
}

// Brain

export function agentBrainQuery(agentId: string, projectId?: string) {
  return queryOptions({
    queryKey: keys.agentBrain(agentId, projectId),
    queryFn: ({ signal }) =>
      api.get<BrainView>(`/agents/${agentId}/brain`, { project_id: projectId }, signal),
  });
}

export function useAgentBrain(agentId: string | undefined, projectId?: string, enabled = true) {
  return useQuery({
    ...agentBrainQuery(agentId ?? "", projectId),
    enabled: Boolean(agentId) && enabled,
  });
}

export function useBrainNote(agentId: string | undefined, noteId: string | undefined) {
  return useQuery({
    queryKey: keys.agentBrainNote(agentId ?? "", noteId ?? ""),
    queryFn: ({ signal }) =>
      api.get<BrainNoteDetail>(`/agents/${agentId}/brain/notes/${noteId}`, undefined, signal),
    enabled: Boolean(agentId) && Boolean(noteId),
  });
}

export function useBrainChanges(
  agentId: string | undefined,
  query: { project_id?: string; job_id?: string; status?: string } = {},
  enabled = true,
) {
  return useQuery({
    queryKey: keys.agentBrainChanges(agentId ?? "", query),
    queryFn: ({ signal }) =>
      api.get<BrainChange[]>(`/agents/${agentId}/brain/changes`, query, signal),
    enabled: Boolean(agentId) && enabled,
  });
}

export function useSetBrainCore(agentId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: BrainCoreInput) =>
      api.put<BrainCore>(`/agents/${agentId}/brain/core`, input),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["agent-brain", agentId] }),
  });
}

export function useCreateBrainNote(agentId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: BrainNoteInput) =>
      api.post<BrainNoteDetail>(`/agents/${agentId}/brain/notes`, input),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["agent-brain", agentId] }),
  });
}

export function useUpdateBrainNote(agentId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ noteId, input }: { noteId: string; input: BrainNoteUpdateInput }) =>
      api.patch<BrainNoteDetail>(`/agents/${agentId}/brain/notes/${noteId}`, input),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["agent-brain", agentId] }),
  });
}

export function useDeleteBrainNote(agentId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (noteId: string) => api.delete(`/agents/${agentId}/brain/notes/${noteId}`),
    onSuccess: (_data, noteId) => {
      queryClient.removeQueries({
        queryKey: keys.agentBrainNote(agentId, noteId),
        exact: true,
        type: "inactive",
      });
      return queryClient.invalidateQueries({
        queryKey: ["agent-brain", agentId],
        predicate: (query) => query.queryKey[2] !== "note" || query.queryKey[3] !== noteId,
      });
    },
  });
}

let nextOptimisticPin = 0;

function updateBrainPins(
  queryClient: QueryClient,
  agentId: string,
  updater: (pins: BrainPin[], projectId: string | null) => BrainPin[],
  targetProjectId?: string | null,
) {
  for (const [queryKey, view] of queryClient.getQueriesData<BrainView>({
    queryKey: ["agent-brain", agentId],
  })) {
    if (!view || queryKey[2] === "note" || queryKey[2] === "changes") continue;
    let next = view;
    if (view.common && (targetProjectId === undefined || targetProjectId === null)) {
      const pins = updater(view.common.pins, null);
      if (pins !== view.common.pins) next = { ...next, common: { ...view.common, pins } };
    }
    if (
      view.project &&
      (targetProjectId === undefined || targetProjectId === view.project.project_id)
    ) {
      const pins = updater(view.project.pins, view.project.project_id);
      if (pins !== view.project.pins) next = { ...next, project: { ...view.project, pins } };
    }
    if (next !== view) queryClient.setQueryData<BrainView>(queryKey, next);
  }
}

export function usePinBrainRule(agentId: string) {
  return useOptimisticMutation<BrainPinInput, BrainPin>({
    scope: `brain-pins:${agentId}`,
    filters: [{ queryKey: ["agent-brain", agentId] }],
    mutationFn: (input) => api.post<BrainPin>(`/agents/${agentId}/brain/pins`, input),
    patch: (input) => {
      const rule = input.rule.trim();
      if (!rule) return undefined;
      const tempId = `optimistic-${++nextOptimisticPin}`;
      const pin: BrainPin = {
        id: tempId,
        agent_id: agentId,
        project_id: input.project_id ?? null,
        rule,
        pinned_by: null,
        created_at: Date.now(),
      };
      return (queryClient) =>
        updateBrainPins(
          queryClient,
          agentId,
          (pins) => (pins.some((item) => item.id === tempId) ? pins : [...pins, pin]),
          pin.project_id,
        );
    },
    applyAnswer: (queryClient, created) =>
      updateBrainPins(
        queryClient,
        agentId,
        (pins) => (pins.some((item) => item.id === created.id) ? pins : [...pins, created]),
        created.project_id,
      ),
    invalidate: [["agent-brain", agentId]],
  });
}

export function useUnpinBrainRule(agentId: string) {
  return useOptimisticMutation<string>({
    scope: `brain-pins:${agentId}`,
    filters: [{ queryKey: ["agent-brain", agentId] }],
    mutationFn: (pinId) => api.delete(`/agents/${agentId}/brain/pins/${pinId}`),
    patch: (pinId) => (queryClient) =>
      updateBrainPins(queryClient, agentId, (pins) =>
        pins.some((item) => item.id === pinId) ? pins.filter((item) => item.id !== pinId) : pins,
      ),
    invalidate: [["agent-brain", agentId]],
  });
}

export function useUndoBrainChange(agentId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (changeId: string) =>
      api.post<BrainChange>(`/agents/${agentId}/brain/changes/${changeId}/undo`),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["agent-brain", agentId] }),
  });
}

export function useAcceptBrainChange(agentId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (changeId: string) =>
      api.post<BrainChange>(`/agents/${agentId}/brain/changes/${changeId}/accept`),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["agent-brain", agentId] }),
  });
}

export function useRejectBrainChange(agentId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (changeId: string) =>
      api.post<BrainChange>(`/agents/${agentId}/brain/changes/${changeId}/reject`),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["agent-brain", agentId] }),
  });
}
