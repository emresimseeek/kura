import { MutationCache, QueryCache, QueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { errorMessage, isErrorShown } from "@/lib/errors";
import { ApiError } from "./client";
import { keepTime, staleTime } from "./freshness";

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

/** What is gone, or closed to this person by now, must not stay on screen. */
function forgetLost(queryCache: QueryCache) {
  queryCache.subscribe((event) => {
    if (event.type !== "updated" || event.action.type !== "error") return;
    const { error } = event.action;
    const lost = error instanceof ApiError && (error.status === 403 || error.status === 404);
    if (!lost || event.query.state.data === undefined) return;
    event.query.setState({ ...event.query.state, data: undefined, dataUpdatedAt: 0 });
  });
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
  const queryCache = new QueryCache();
  forgetLost(queryCache);
  return new QueryClient({
    defaultOptions: { queries: { staleTime, gcTime: keepTime, retry: shouldRetry } },
    queryCache,
    mutationCache,
  });
}

export const queryClient = createQueryClient();
