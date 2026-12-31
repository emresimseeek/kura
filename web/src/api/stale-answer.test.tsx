import { QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { useIssueTexts } from "@/features/issues/detail/texts";
import { usePageDraft } from "@/features/wiki/use-page-draft";
import { clearDrafts } from "@/lib/drafts";
import { makeDetail, makeIssue } from "@/test/fixtures";
import { type ApiCall, mockApi, problem } from "@/test/mock-api";
import { setLive } from "./freshness";
import { placeIssue } from "./issue-cache";
import { useIssue } from "./issues";
import { keys } from "./keys";
import { connectLive } from "./live";
import { createQueryClient } from "./query-client";
import type { IssueDetail, Page } from "./types";
import { usePage } from "./wiki";

afterEach(() => {
  setLive(false);
  clearDrafts();
});

interface Text {
  title: string;
  revision: number;
}

/**
 * Something with a title and a text on a server whose answers wait until the test gives them. A read
 * says what was true when it was asked, however late it arrives.
 */
function serve<T extends Text>(start: T, path: string, ...otherPaths: string[]) {
  const server = { now: start };
  const reads: (() => void)[] = [];
  const writes: (() => void)[] = [];
  const read = () => {
    const then = server.now;
    return new Promise((resolve) => reads.push(() => resolve(then)));
  };
  const write = ({ body }: ApiCall) =>
    new Promise((resolve) => {
      writes.push(() => {
        const { revision, description, body: text, title } = body as Record<string, unknown>;
        if (revision !== server.now.revision) return resolve(problem(409, "stale"));
        server.now = {
          ...server.now,
          ...(title !== undefined && { title }),
          ...(description !== undefined && { description }),
          ...(text !== undefined && { body: text }),
          revision: server.now.revision + 1,
        };
        resolve(server.now);
      });
    });
  const calls = mockApi({
    ...Object.fromEntries([path, ...otherPaths].map((each) => [`GET ${each}`, read])),
    [`PATCH ${path}`]: write,
  });
  return {
    server,
    reads,
    writes,
    /** The revisions that changes were sent with. */
    sent: () =>
      calls.filter(({ method }) => method === "PATCH").map(({ body }) => (body as Text).revision),
  };
}

function client() {
  const queryClient = createQueryClient();
  queryClient.setQueryData(keys.account, { id: "me" });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  );
  return { queryClient, wrapper };
}

const before = makeDetail({ id: "i1", key: "KEY-1", title: "Title", description: "Before." });

/** The issue on screen, opened by its ID or key, while the live connection is up. */
function openIssue(ref: string) {
  const api = serve<IssueDetail>(before, "/issues/i1", "/issues/KEY-1");
  const { queryClient, wrapper } = client();
  setLive(true);
  const key = ref === before.id ? keys.issue(ref) : keys.issueByKey("w", ref);
  queryClient.setQueryData(key, before);
  const view = renderHook(
    () => {
      const issue = useIssue("w", ref).data ?? before;
      return { issue, texts: useIssueTexts(issue) };
    },
    { wrapper },
  );
  return {
    ...api,
    queryClient,
    key,
    now: () => view.result.current,
    do: (change: (texts: ReturnType<typeof useIssueTexts>) => void) =>
      act(async () => change(view.result.current.texts)),
  };
}

type OpenIssue = ReturnType<typeof openIssue>;

async function saveDescription(issue: OpenIssue) {
  await issue.do((texts) => texts.setText("After."));
  await issue.do((texts) => texts.save());
  await act(async () => issue.writes.shift()?.());
  await waitFor(() => expect(issue.now().texts.dirty).toBe(false));
}

/** What the person does next, which nobody else had a part in. */
async function rename(issue: OpenIssue) {
  await issue.do((texts) => texts.setTitle("New title"));
  await issue.do((texts) => texts.saveTitle());
  expect(issue.sent()).toEqual([1, 2]);
  await act(async () => issue.writes.shift()?.());
  await waitFor(() => expect(issue.now().texts.dirty).toBe(false));
  expect(issue.now().texts.conflict).toBe(false);
  expect(issue.server.now).toMatchObject({ title: "New title", description: "After." });
}

it.each(["i1", "KEY-1"])(
  "keeps a save that was answered before an older read of %s",
  async (ref) => {
    const issue = openIssue(ref);
    let loaded: Promise<void> | undefined;
    await act(async () => {
      loaded = issue.queryClient.invalidateQueries({ queryKey: issue.key, exact: true });
    });
    expect(issue.reads).toHaveLength(1);
    await saveDescription(issue);
    await act(async () => {
      issue.reads.shift()?.();
      await loaded;
    });
    expect(issue.queryClient.getQueryData(issue.key)).toMatchObject({
      description: "After.",
      revision: 2,
    });
    await rename(issue);
  },
);

it("keeps it when the older read was asked for because of a live message", async () => {
  const sockets: FakeSocket[] = [];
  class FakeSocket {
    onopen?: () => void;
    onmessage?: (event: { data: string }) => void;
    constructor() {
      sockets.push(this);
    }
    close() {}
  }
  vi.stubGlobal("WebSocket", FakeSocket);
  const issue = openIssue("i1");
  // Marked once the message is dealt with.
  issue.queryClient.setQueryData(keys.page("other"), {});
  const disconnect = connectLive(issue.queryClient);
  try {
    await act(async () => {
      sockets[0]?.onopen?.();
      sockets[0]?.onmessage?.({
        data: JSON.stringify({ kind: "comment.created", workspace_id: "w", issue_id: "i1" }),
      });
    });
    await waitFor(() => expect(issue.reads).toHaveLength(1));
    await saveDescription(issue);
    await act(async () => issue.reads.shift()?.());
    await waitFor(() =>
      expect(issue.queryClient.getQueryState(keys.page("other"))?.isInvalidated).toBe(true),
    );
    expect(issue.queryClient.getQueryData(issue.key)).toMatchObject({
      description: "After.",
      revision: 2,
    });
    await rename(issue);
  } finally {
    disconnect();
  }
});

it("keeps it when an older read of its parent shows it", async () => {
  const issue = openIssue("i1");
  await saveDescription(issue);
  const older = makeIssue({ id: "i1", title: "Title", revision: 1 });
  await act(async () => {
    placeIssue(issue.queryClient, "w", makeDetail({ id: "parent", children: [older] }));
  });
  expect(issue.queryClient.getQueryData(issue.key)).toMatchObject({ revision: 2 });
  await rename(issue);
});

it("still shows that somebody else saved in the meantime", async () => {
  const issue = openIssue("i1");
  await issue.do((texts) => texts.setText("Mine."));
  issue.server.now = { ...before, description: "Theirs.", revision: 2 };
  let loaded: Promise<void> | undefined;
  await act(async () => {
    loaded = issue.queryClient.invalidateQueries({ queryKey: issue.key, exact: true });
  });
  await act(async () => {
    issue.reads.shift()?.();
    await loaded;
  });
  await waitFor(() => expect(issue.now().texts.conflict).toBe(true));
});

it("believes a server that was put back to an older revision", async () => {
  const issue = openIssue("i1");
  await saveDescription(issue);
  issue.server.now = before;
  let loaded: Promise<void> | undefined;
  await act(async () => {
    loaded = issue.queryClient.invalidateQueries({ queryKey: issue.key, exact: true });
  });
  await act(async () => {
    issue.reads.shift()?.();
    await loaded;
  });
  expect(issue.queryClient.getQueryData(issue.key)).toMatchObject({
    description: "Before.",
    revision: 1,
  });
});

it("keeps the save of a wiki page that was answered before an older read", async () => {
  const start = {
    id: "p1",
    title: "Title",
    body: "Before.",
    revision: 1,
    standard_missing: [],
  } as unknown as Page;
  const api = serve<Page>(start, "/pages/p1");
  const { queryClient, wrapper } = client();
  queryClient.setQueryData(keys.page("p1"), start);
  const view = renderHook(
    () => {
      const page = usePage("p1").data ?? start;
      return { page, draft: usePageDraft(page) };
    },
    { wrapper },
  );
  const draft = () => view.result.current.draft;

  await act(async () => {
    void queryClient.invalidateQueries({ queryKey: keys.page("p1") });
  });
  const older = api.reads.shift();
  await act(async () => draft().setText("After."));
  await act(async () => void draft().save());
  await act(async () => api.writes.shift()?.());
  // The save asks again, and the older read no longer counts.
  await waitFor(() => expect(api.reads).toHaveLength(1));
  await act(async () => {
    older?.();
    api.reads.shift()?.();
  });
  await waitFor(() => expect(draft().dirty).toBe(false));
  await act(async () => draft().setTitle("New title"));
  await act(async () => void draft().save());
  expect(api.sent()).toEqual([1, 2]);
  expect(view.result.current.page).toMatchObject({ body: "After.", revision: 2 });
});
