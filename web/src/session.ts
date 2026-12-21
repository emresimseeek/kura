import type { QueryClient } from "@tanstack/react-query";
import { setUnauthenticatedHandler } from "@/api/client";
import { keys } from "@/api/keys";
import type { router as appRouter } from "@/router";

/** When the server ends the session, forgets everything and opens sign-in. */
export function watchSession(queryClient: QueryClient, router: typeof appRouter) {
  setUnauthenticatedHandler(() => {
    // Without an account in the cache there was no session to lose, and the route guards decide.
    if (!queryClient.getQueryData(keys.account)) return;
    queryClient.clear();
    void router.navigate({ to: "/sign-in", search: { redirect: router.state.location.href } });
  });
}
