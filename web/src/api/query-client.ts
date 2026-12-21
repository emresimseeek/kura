import { MutationCache, QueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { errorMessage, isErrorShown } from "@/lib/errors";
import { ApiError } from "./client";

declare module "@tanstack/react-query" {
  interface Register {
    mutationMeta: {
      /** Set this when the screen shows the error itself. Otherwise it appears as a toast, unless a FormError has it. */
      silent?: boolean;
    };
  }
}

/** Only failures that can pass are retried: no connection, or a server error. */
function shouldRetry(failures: number, error: unknown): boolean {
  const temporary = !(error instanceof ApiError) || error.status === 0 || error.status >= 500;
  return temporary && failures < 2;
}

/** Long enough for a form or a dialog to show the error in its own place. */
const toastDelay = 100;

export function createQueryClient(): QueryClient {
  const mutationCache = new MutationCache();
  mutationCache.subscribe((event) => {
    if (event.type !== "updated" || event.action.type !== "error") return;
    if (event.mutation.meta?.silent) return;
    const { error } = event.action;
    setTimeout(() => {
      if (!isErrorShown(error)) toast.error(errorMessage(error));
    }, toastDelay);
  });
  return new QueryClient({
    defaultOptions: { queries: { staleTime: 30_000, retry: shouldRetry } },
    mutationCache,
  });
}

export const queryClient = createQueryClient();
