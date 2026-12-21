import { QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory } from "@tanstack/react-router";
import { render } from "@testing-library/react";
import type { ReactNode } from "react";
import { vi } from "vitest";
import { createQueryClient } from "@/api/query-client";
import { App } from "@/app";
import { TooltipProvider } from "@/components/ui/tooltip";
import { createAppRouter } from "@/router";
import { watchSession } from "@/session";

/** A socket that never connects, so tests need no server. */
class QuietSocket {
  close() {}
}

function testClient() {
  const queryClient = createQueryClient();
  queryClient.setDefaultOptions({ queries: { retry: false } });
  return queryClient;
}

/** Renders one component with a cache. For screens that use links or params, use renderApp. */
export function renderWithClient(children: ReactNode) {
  const queryClient = testClient();
  const view = render(
    <QueryClientProvider client={queryClient}>
      <TooltipProvider>{children}</TooltipProvider>
    </QueryClientProvider>,
  );
  return { ...view, queryClient };
}

/** Opens the whole app at a path. Answer its requests with mockApi first. */
export function renderApp(path: string) {
  vi.stubGlobal("WebSocket", QuietSocket);
  const queryClient = testClient();
  const router = createAppRouter(queryClient, createMemoryHistory({ initialEntries: [path] }));
  watchSession(queryClient, router);
  return { ...render(<App router={router} queryClient={queryClient} />), router, queryClient };
}
