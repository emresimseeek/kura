import { type QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, renderHook, screen, waitFor } from "@testing-library/react";
import { type ReactNode, useState } from "react";
import { useIssueTexts } from "@/features/issues/detail/texts";
import { TitleInput } from "@/features/issues/title-input";
import { usePageDraft } from "@/features/wiki/use-page-draft";
import { clearDrafts } from "@/lib/drafts";
import { makeDetail, makeIssue } from "@/test/fixtures";
import { type ApiCall, mockApi, problem } from "@/test/mock-api";
import { setLive } from "./freshness";
import { applyPatch, patchFromAnswer, placeIssue } from "./issue-cache";
import { issueQuery, useIssue, useIssues, useSaveIssueTexts } from "./issues";
import { keys } from "./keys";
import { connectLive } from "./live";
import { createQueryClient } from "./query-client";
import type { IssueDetail, IssueList, Page } from "./types";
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
  /** Each takes what the server says instead, when it read later than it was asked. */
  const reads: ((later?: T) => void)[] = [];
  const writes: (() => void)[] = [];
  const read = ({ path }: ApiCall) => {
    const then = server.now;
    return new Promise((resolve) => {
      reads.push((later) => {
        const now = later ?? then;
        resolve(path.endsWith("/issues") ? { items: [now], total: 1 } : now);
      });
    });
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

/** Starts a read that the server answers from what is true now, and gives its answer later. */
async function reload(issue: OpenIssue) {
  let loaded: Promise<void> | undefined;
  await act(async () => {
    loaded = issue.queryClient.invalidateQueries({ queryKey: issue.key, exact: true });
  });
  expect(issue.reads).toHaveLength(1);
  return (later?: IssueDetail) =>
    act(async () => {
      issue.reads.shift()?.(later);
      await loaded;
    });
}

/** A live connection that says what the test tells it to. */
async function connect(queryClient: QueryClient) {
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
  const disconnect = connectLive(queryClient);
  await act(async () => sockets[0]?.onopen?.());
  const tell = () =>
    act(async () =>
      sockets[0]?.onmessage?.({
        data: JSON.stringify({ kind: "comment.created", workspace_id: "w", issue_id: "i1" }),
      }),
    );
  return { tell, disconnect };
}

it.each(["i1", "KEY-1"])(
  "keeps a save that was answered before an older read of %s",
  async (ref) => {
    const issue = openIssue(ref);
    const answer = await reload(issue);
    await saveDescription(issue);
    await answer();
    expect(issue.queryClient.getQueryData(issue.key)).toMatchObject({
      description: "After.",
      revision: 2,
    });
    await rename(issue);
  },
);

it("keeps a title that was saved before an older read, for the description after it", async () => {
  const issue = openIssue("KEY-1");
  const answer = await reload(issue);
  await issue.do((texts) => texts.setTitle("New title"));
  await issue.do((texts) => texts.saveTitle());
  await act(async () => issue.writes.shift()?.());
  await waitFor(() => expect(issue.now().texts.dirty).toBe(false));
  await answer();
  expect(issue.queryClient.getQueryData(issue.key)).toMatchObject({
    title: "New title",
    revision: 2,
  });
  await saveDescription(issue);
  expect(issue.sent()).toEqual([1, 2]);
  expect(issue.server.now).toMatchObject({ title: "New title", description: "After." });
});

it.each([
  ["i1", "KEY-1"],
  ["KEY-1", "i1"],
])("keeps a save made on %s when an older read by %s arrives", async (shown, asked) => {
  const issue = openIssue(shown);
  // Nothing is cached under the other name yet, as for a link that is pointed at.
  let other: Promise<IssueDetail> | undefined;
  await act(async () => {
    other = issue.queryClient.fetchQuery(issueQuery("w", asked));
  });
  await saveDescription(issue);
  await act(async () => {
    issue.reads.shift()?.();
    await other;
  });
  for (const key of [keys.issue("i1"), keys.issueByKey("w", "KEY-1")]) {
    expect(issue.queryClient.getQueryData(key)).toMatchObject({ revision: 2 });
  }
  await rename(issue);
});

it("takes what changed besides the texts, which leaves the revision as it is", async () => {
  const issue = openIssue("i1");
  const answer = await reload(issue);
  await saveDescription(issue);
  await answer({ ...issue.server.now, label_ids: ["label"] });
  expect(issue.queryClient.getQueryData(issue.key)).toMatchObject({ label_ids: ["label"] });
});

it("keeps it when the older read was asked for because of a live message", async () => {
  const issue = openIssue("i1");
  // Marked once the message is dealt with.
  issue.queryClient.setQueryData(keys.page("other"), {});
  const { tell, disconnect } = await connect(issue.queryClient);
  try {
    await tell();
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

const theirs = { ...before, title: "Their title", description: "Theirs.", revision: 2 };
const summary = makeIssue({ id: "i1", key: "KEY-1", title: "Their title", revision: 2 });

// A newer revision over the description that is still here would pass for the person's own.
it.each([
  [
    "its parent",
    (queryClient: QueryClient) => {
      const parent = makeDetail({ id: "parent", children: [summary] });
      // The open issue is behind, so it is asked for again.
      expect(placeIssue(queryClient, "w", parent).unsure).toContainEqual(keys.issue("i1"));
    },
  ],
  [
    "the answer to a move",
    (queryClient: QueryClient) => applyPatch(queryClient, patchFromAnswer(summary)),
  ],
])("shows a conflict when only %s tells that somebody else saved", async (_, hear) => {
  const issue = openIssue("i1");
  issue.server.now = theirs;
  await act(async () => hear(issue.queryClient));
  await issue.do((texts) => texts.setText("Mine."));
  await issue.do((texts) => texts.save());
  await act(async () => issue.writes.shift()?.());
  // Asked by the write that failed, and again by the draft, in place of the first.
  await waitFor(() => expect(issue.reads).toHaveLength(2));
  await act(async () => {
    for (const read of issue.reads.splice(0)) read();
  });
  await waitFor(() => expect(issue.now().texts.conflict).toBe(true));
  expect(issue.server.now.description).toBe("Theirs.");
});

it("still shows that somebody else saved in the meantime", async () => {
  const issue = openIssue("i1");
  await issue.do((texts) => texts.setText("Mine."));
  issue.server.now = theirs;
  const answer = await reload(issue);
  await answer();
  await waitFor(() => expect(issue.now().texts.conflict).toBe(true));
});

it("believes a server that was put back to an older revision", async () => {
  const issue = openIssue("i1");
  await saveDescription(issue);
  issue.server.now = before;
  const answer = await reload(issue);
  await answer();
  expect(issue.queryClient.getQueryData(issue.key)).toMatchObject({
    description: "Before.",
    revision: 1,
  });
});

it("believes it too when a live message is what tells of it", async () => {
  const issue = openIssue("i1");
  await saveDescription(issue);
  issue.server.now = before;
  const { tell, disconnect } = await connect(issue.queryClient);
  try {
    await tell();
    await waitFor(() => expect(issue.reads).toHaveLength(1));
    await act(async () => issue.reads.shift()?.());
    // The entry is ahead of that answer, so the issue is asked for once more.
    await waitFor(() => expect(issue.reads).toHaveLength(1));
    await act(async () => issue.reads.shift()?.());
    await waitFor(() =>
      expect(issue.queryClient.getQueryData(issue.key)).toMatchObject({ revision: 1 }),
    );
  } finally {
    disconnect();
  }
});

/** The first issue of the list, with its revision and the field that renames it in place. */
function Row() {
  const item = useIssues("w", {}).data?.items[0];
  const [renamed, setRenamed] = useState(0);
  if (!item) return null;
  return (
    <>
      <output>{item.revision}</output>
      <TitleInput key={renamed} issue={item} onDone={() => setRenamed((count) => count + 1)} />
    </>
  );
}

/** The issue as a row of a list, which can be renamed in place. */
function openList() {
  const api = serve<IssueDetail>(before, "/issues/i1", "/workspaces/w/issues");
  const { queryClient, wrapper: Wrapper } = client();
  setLive(true);
  const key = keys.issueList("w", {});
  queryClient.setQueryData<IssueList>(key, { items: [before], total: 1 });
  render(
    <Wrapper>
      <Row />
    </Wrapper>,
  );
  const row = () => queryClient.getQueryData<IssueList>(key)?.items[0];
  return {
    ...api,
    queryClient,
    wrapper: Wrapper,
    row,
    rename: (title: string) => {
      const field = screen.getByRole("textbox");
      fireEvent.change(field, { target: { value: title } });
      fireEvent.blur(field);
    },
    /** Like reload, and waits until the row shows what the cache then holds. */
    reload: async () => {
      let loaded: Promise<void> | undefined;
      await act(async () => {
        loaded = queryClient.invalidateQueries({ queryKey: key, exact: true });
      });
      expect(api.reads).toHaveLength(1);
      return async () => {
        await act(async () => {
          api.reads.shift()?.();
          await loaded;
        });
        await waitFor(() =>
          expect(screen.getByRole("status")).toHaveTextContent(String(row()?.revision)),
        );
      };
    },
  };
}

it("renames a row with the revision of a save that an older list answer came after", async () => {
  const list = openList();
  const view = renderHook(() => useSaveIssueTexts(), { wrapper: list.wrapper });
  const answer = await list.reload();
  let saving: Promise<unknown> | undefined;
  await act(async () => {
    saving = view.result.current.mutateAsync({ id: "i1", description: "After.", revision: 1 });
  });
  await act(async () => {
    list.writes.shift()?.();
    await saving;
  });
  await answer();
  expect(list.row()).toMatchObject({ revision: 2 });
  await act(async () => list.rename("New title"));
  expect(list.sent()).toEqual([1, 2]);
  await act(async () => list.writes.shift()?.());
  expect(list.server.now).toMatchObject({ title: "New title", description: "After." });
});

it("keeps the new title of a row when an older list answer arrives", async () => {
  const list = openList();
  const answer = await list.reload();
  await act(async () => list.rename("New title"));
  await act(async () => list.writes.shift()?.());
  await answer();
  expect(list.row()).toMatchObject({ title: "New title", revision: 2 });
  await act(async () => list.rename("Newer title"));
  expect(list.sent()).toEqual([1, 2]);
  // Left on its way, it would be laid over the lists of the next test.
  await act(async () => list.writes.shift()?.());
  expect(list.server.now).toMatchObject({ title: "Newer title" });
});

it("believes a server that was put back, in a list too", async () => {
  const list = openList();
  await act(async () => list.rename("New title"));
  await act(async () => list.writes.shift()?.());
  await waitFor(() => expect(list.row()).toMatchObject({ revision: 2 }));
  list.server.now = before;
  const answer = await list.reload();
  await answer();
  expect(list.row()).toMatchObject({ title: "Title", revision: 1 });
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
