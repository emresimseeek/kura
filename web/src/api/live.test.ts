import { QueryClient } from "@tanstack/react-query";
import { makeDetail, makeIssue } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import * as appBuild from "./app-build";
import { keys } from "./keys";
import { connectLive, reconnectDelay, staleKeys } from "./live";
import type { IssueList } from "./types";

describe("reconnectDelay", () => {
  it("grows, stays below a limit and is spread out", () => {
    expect([0, 1, 2, 10].map((attempt) => reconnectDelay(attempt, 1))).toEqual([
      1_000, 2_000, 4_000, 30_000,
    ]);
    expect(reconnectDelay(2, 0)).toBe(2_000);
  });
});

describe("staleKeys", () => {
  it("loads only the issue templates of the project after one of them changed", () => {
    expect(
      staleKeys({ kind: "issue_template.updated", workspace_id: "w", project_id: "p" }),
    ).toEqual([keys.issueTemplates("p")]);
  });

  it("covers what waits from GitHub when a repository was read", () => {
    const stale = staleKeys({ kind: "repository.read", workspace_id: "w", project_id: "p" });
    expect(stale).toContainEqual(["github-box", "p"]);
    expect(stale).toContainEqual(["github-text"]);
    expect(stale).toContainEqual(["workspace", "w"]);
  });

  it("covers lists and open issues when an issue changes", () => {
    const stale = staleKeys({
      kind: "issue.updated",
      workspace_id: "w",
      project_id: "p",
      issue_id: "i",
    });
    expect(stale).toContainEqual(keys.issues("w"));
    expect(stale).toContainEqual(keys.pinnedFilters("w"));
    expect(stale).toContainEqual(keys.needsYou("w"));
    expect(stale).toContainEqual(["issue"]);
    expect(stale).toContainEqual(keys.project("p"));
    expect(stale).not.toContainEqual(["pages"]);
  });

  it("loads only the runs of an issue after a program told what one used", () => {
    expect(
      staleKeys({ kind: "issue.usage", workspace_id: "w", project_id: "p", issue_id: "i" }),
    ).toEqual([keys.issueRuns("i")]);
  });

  it("covers the tree when a page changes", () => {
    const stale = staleKeys({ kind: "page.moved", workspace_id: "w", page_id: "x" });
    expect(stale).toContainEqual(["pages"]);
    expect(stale).not.toContainEqual(keys.issues("w"));
  });
});

describe("connectLive", () => {
  const sockets: FakeSocket[] = [];

  class FakeSocket {
    onopen?: () => void;
    onclose?: (event: { code: number }) => void;
    onmessage?: (event: { data: string }) => void;
    readonly url: URL;
    constructor(url: URL) {
      this.url = url;
      sockets.push(this);
    }
    close(code = 1006) {
      this.onclose?.({ code });
    }
  }

  /** The age of the page. It only grows, also from one test to the next. */
  let age = 0;

  beforeEach(() => {
    sockets.length = 0;
    vi.useFakeTimers();
    age += 1_000;
    vi.spyOn(performance, "now").mockImplementation(() => age);
    vi.stubGlobal("WebSocket", FakeSocket);
  });
  afterEach(() => vi.useRealTimers());

  it("asks once for an issue after a burst of messages and changes it in the lists", async () => {
    const issue = makeIssue({ id: "i" });
    const calls = mockApi({ "GET /issues/i": { ...makeDetail(issue), title: "New name" } });
    const client = new QueryClient();
    const list = keys.issueList("w", { project_id: issue.project_id });
    client.setQueryData(list, { items: [issue], total: 1 });
    const invalidate = vi.spyOn(client, "invalidateQueries");
    const disconnect = connectLive(client);
    expect(sockets[0]?.url.pathname).toBe("/api/v1/live");
    sockets[0]?.onopen?.();
    expect(invalidate).not.toHaveBeenCalled();

    const data = JSON.stringify({ kind: "issue.updated", workspace_id: "w", issue_id: "i" });
    sockets[0]?.onmessage?.({ data });
    sockets[0]?.onmessage?.({ data });
    await vi.advanceTimersByTimeAsync(200);
    expect(calls).toHaveLength(1);
    expect(client.getQueryData<IssueList>(list)?.items[0]?.title).toBe("New name");
    disconnect();
  });

  it("loads the inbox again after a notification, which names its issue", async () => {
    const calls = mockApi({});
    const client = new QueryClient();
    const inbox = keys.notificationList({});
    client.setQueryData(inbox, { items: [], unread: 0 });
    const disconnect = connectLive(client);
    sockets[0]?.onopen?.();
    const data = JSON.stringify({ kind: "notification", workspace_id: "w", issue_id: "i" });
    sockets[0]?.onmessage?.({ data });
    await vi.advanceTimersByTimeAsync(200);
    expect(client.getQueryState(inbox)?.isInvalidated).toBe(true);
    expect(calls).toHaveLength(0);
    disconnect();
  });

  it("reconnects and then refetches everything", () => {
    const client = new QueryClient();
    const invalidate = vi.spyOn(client, "invalidateQueries");
    const disconnect = connectLive(client);
    sockets[0]?.onopen?.();
    sockets[0]?.close();
    vi.advanceTimersByTime(1_000);
    expect(sockets).toHaveLength(2);
    sockets[1]?.onopen?.();
    expect(invalidate).toHaveBeenCalledWith();
    disconnect();
    vi.advanceTimersByTime(60_000);
    expect(sockets).toHaveLength(2);
  });

  it("asks for the changes since the page began to load, and loads all when they are too many", () => {
    const client = new QueryClient();
    const invalidate = vi.spyOn(client, "invalidateQueries");
    connectLive(client)();
    // Without a connection it was told of nothing, so it still asks from the start.
    age += 700;
    const disconnect = connectLive(client);
    const [first, second] = sockets.map(({ url }) => Number(url.searchParams.get("back")));
    expect(second).toBe((first ?? 0) + 700);
    sockets[1]?.onopen?.();
    expect(invalidate).not.toHaveBeenCalled();
    sockets[1]?.onmessage?.({ data: JSON.stringify({ kind: "missed" }) });
    expect(invalidate).toHaveBeenCalledWith();
    // It knows everything until here, so another connection of this page asks only for what is new.
    disconnect();
    age += 200;
    connectLive(client)();
    expect(sockets[2]?.url.searchParams.get("back")).toBe("5200");
  });

  it("hears which build the server has, and loads nothing because of it", () => {
    const client = new QueryClient();
    const invalidate = vi.spyOn(client, "invalidateQueries");
    const heard = vi.spyOn(appBuild, "heardBuild");
    const disconnect = connectLive(client);
    sockets[0]?.onopen?.();
    sockets[0]?.onmessage?.({ data: JSON.stringify({ kind: "build", build: "b" }) });
    vi.advanceTimersByTime(1_000);
    expect(heard).toHaveBeenCalledWith("b");
    expect(invalidate).not.toHaveBeenCalled();
    disconnect();
  });

  it("does not refresh project, sprint, or release counts on comments or title edits", async () => {
    const issue = makeDetail({
      ...makeIssue({ id: "i", updated_at: 100, sprint_id: "s1" }),
      release_ids: ["r1"],
    });
    mockApi({ "GET /issues/i": { ...issue, comment_count: issue.comment_count + 1 } });
    const client = new QueryClient();
    client.setQueryData(keys.issue(issue.id), issue);
    client.setQueryData(keys.projects("w"), []);
    client.setQueryData(keys.project(issue.project_id), {});
    client.setQueryData(keys.sprints(issue.project_id), []);
    client.setQueryData(keys.releases(issue.project_id), []);
    const disconnect = connectLive(client);
    sockets[0]?.onopen?.();
    const data = JSON.stringify({
      kind: "comment.created",
      workspace_id: "w",
      project_id: issue.project_id,
      issue_id: issue.id,
    });
    sockets[0]?.onmessage?.({ data });
    await vi.advanceTimersByTimeAsync(200);
    expect(client.getQueryState(keys.projects("w"))?.isInvalidated).toBe(false);
    expect(client.getQueryState(keys.project(issue.project_id))?.isInvalidated).toBe(false);
    expect(client.getQueryState(keys.sprints(issue.project_id))?.isInvalidated).toBe(false);
    expect(client.getQueryState(keys.releases(issue.project_id))?.isInvalidated).toBe(false);
    disconnect();
  });

  it("waits long after having too many connections, though each one opens", () => {
    const disconnect = connectLive(new QueryClient());
    for (const tries of [1, 2]) {
      expect(sockets).toHaveLength(tries);
      sockets.at(-1)?.onopen?.();
      sockets.at(-1)?.close(4429);
      vi.advanceTimersByTime(14_000);
      expect(sockets).toHaveLength(tries);
      vi.advanceTimersByTime(17_000);
    }
    disconnect();
  });
});
