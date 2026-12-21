import { type QueryClient, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import { limits } from "./limits";
import type {
  BulkResult,
  IssueDetail,
  IssueInput,
  IssueUrl,
  IssueUrlCreate,
  PullRequestState,
  StoredFile,
  Timer,
} from "./types";

/** Lists, open issues and the counts of projects. */
function refreshIssues(queryClient: QueryClient) {
  return Promise.all(
    [["issues"], ["issue"], ["project"], ["workspace"]].map((queryKey) =>
      queryClient.invalidateQueries({ queryKey }),
    ),
  );
}

function useIssueChange<Input, Result>(
  mutationFn: (input: Input) => Promise<Result>,
  meta?: { silent: boolean },
) {
  const queryClient = useQueryClient();
  return useMutation({ mutationFn, meta, onSuccess: () => refreshIssues(queryClient) });
}

// Links and pull requests

/** Takes the ID of the issue. */
export function useIssueUrls(issueId: string) {
  return useQuery({
    queryKey: keys.issueUrls(issueId),
    queryFn: ({ signal }) => api.get<IssueUrl[]>(`/issues/${issueId}/urls`, undefined, signal),
  });
}

/** The form shows the error. */
export function useAddIssueUrl(issueId: string) {
  return useIssueChange(
    (input: IssueUrlCreate) => api.post<IssueUrl>(`/issues/${issueId}/urls`, input),
    { silent: true },
  );
}

/** The form shows the error. */
export function useUpdateIssueUrl() {
  return useIssueChange(
    ({ id, ...input }: { id: string; title?: string; state?: PullRequestState }) =>
      api.patch<IssueUrl>(`/issue-urls/${id}`, input),
    { silent: true },
  );
}

/** Ask in a ConfirmDialog, which shows the error. */
export function useDeleteIssueUrl() {
  return useIssueChange((id: string) => api.delete(`/issue-urls/${id}`), { silent: true });
}

// Copies and labels

export function useDuplicateIssue() {
  return useIssueChange(({ id, title }: { id: string; title?: string }) =>
    api.post<IssueDetail>(`/issues/${id}/duplicate`, { title }),
  );
}

export type LabelChange = Pick<IssueInput, "add_label_ids" | "remove_label_ids">;

/**
 * Adds and removes labels of many issues. Their other labels stay. The answer names the issues
 * that could not be changed.
 */
export function useBulkLabels() {
  return useIssueChange(async ({ ids, ...change }: LabelChange & { ids: string[] }) => {
    const result: BulkResult = { changed: 0, failed: [] };
    for (let start = 0; start < ids.length; start += limits.bulkIssues) {
      const part = await api.post<BulkResult>("/issues/bulk", {
        ids: ids.slice(start, start + limits.bulkIssues),
        change,
      });
      result.changed += part.changed;
      result.failed.push(...part.failed);
    }
    return result;
  });
}

// The running timer

/** The timer of the signed-in person, or null. Starting another one stops it on the server. */
export function useRunningTimer() {
  return useQuery({
    queryKey: keys.timer,
    queryFn: ({ signal }) => api.get<Timer | null>("/me/timer", undefined, signal),
  });
}

export function useStopRunningTimer() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.post(`/time/${id}/stop`),
    // Also after a failure, because the timer may have been stopped elsewhere.
    onSettled: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.timer }),
        queryClient.invalidateQueries({ queryKey: ["issue"] }),
      ]),
  });
}

// Files for text that is not saved yet

/**
 * Stores files for a new issue before it exists. upload fits the onUpload of the editor. A file
 * is kept only when the saved text uses its address, otherwise it is removed after a day.
 */
export function useDraftUpload(workspaceId: string) {
  const mutation = useMutation({
    mutationFn: (file: File) => api.upload<StoredFile>(`/workspaces/${workspaceId}/files`, file),
  });
  const upload = async (file: File) => {
    const { url, name } = await mutation.mutateAsync(file);
    return { url, name };
  };
  return { upload, isPending: mutation.isPending };
}
