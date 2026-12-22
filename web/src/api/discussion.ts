import { queryOptions, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { Comment, StoredFile } from "./types";

/** An issue or a wiki page, by its ID. Both have comments and files. */
export interface Owner {
  kind: "issue" | "page";
  id: string;
}

const pathOf = ({ kind, id }: Owner) => `/${kind}s/${id}`;

/** Oldest first, replies among them. */
export function commentsQuery(owner: Owner) {
  return queryOptions({
    queryKey: owner.kind === "issue" ? keys.issueComments(owner.id) : keys.pageComments(owner.id),
    queryFn: ({ signal }) => api.get<Comment[]>(`${pathOf(owner)}/comments`, undefined, signal),
  });
}

export function useComments(owner: Owner) {
  return useQuery(commentsQuery(owner));
}

function useOwnerChange<Input, Answer>(
  { kind }: Owner,
  mutationFn: (input: Input) => Promise<Answer>,
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn,
    // The same issue can be cached by ID and by key.
    onSuccess: () => queryClient.invalidateQueries({ queryKey: [kind] }),
  });
}

export function useAddComment(owner: Owner) {
  return useOwnerChange(owner, (input: { body: string; parent_id?: string }) =>
    api.post<Comment>(`${pathOf(owner)}/comments`, input),
  );
}

export function useUpdateComment(owner: Owner) {
  return useOwnerChange(
    owner,
    ({ id, ...input }: { id: string; body?: string; resolved?: boolean }) =>
      api.patch<Comment>(`/comments/${id}`, input),
  );
}

export function useDeleteComment(owner: Owner) {
  return useOwnerChange(owner, (id: string) => api.delete(`/comments/${id}`));
}

/** Stores files that are pasted into or dropped on an editor. Fits its onUpload. */
export function useAttach(owner: Owner) {
  const { mutateAsync } = useOwnerChange(owner, (file: File) =>
    api.upload<StoredFile>(`${pathOf(owner)}/files`, file),
  );
  return async (file: File) => {
    const { url, name } = await mutateAsync(file);
    return { url, name };
  };
}
