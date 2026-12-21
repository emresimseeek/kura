import { type QueryKey, useMutation, useQueryClient } from "@tanstack/react-query";

/**
 * A change whose caller shows the error itself (FormError or ConfirmDialog), so there is no toast.
 * The listed queries load again after it succeeds.
 */
export function useAction<Input = void, Result = void>(
  mutationFn: (input: Input) => Promise<Result>,
  invalidate: readonly QueryKey[] = [],
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn,
    onSuccess: () =>
      Promise.all(invalidate.map((queryKey) => queryClient.invalidateQueries({ queryKey }))),
    meta: { silent: true },
  });
}
