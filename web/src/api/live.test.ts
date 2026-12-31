import { QueryClient, QueryObserver } from "@tanstack/react-query";
import { makeDetail, makeIssue, makeProject, makeProjectDetail } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import * as appBuild from "./app-build";
import { api } from "./client";
import { staleTime } from "./freshness";
import { applyPatch } from "./issue-cache";
import { keys } from "./keys";
import { connectLive, reconnectDelay, staleKeys } from "./live";
import type { IssueDetail, IssueList, ProjectTalk } from "./types";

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

  it("covers the talks of a project on talk.changed", () => {
    expect(
      staleKeys({ kind: "talk.changed", workspace_id: "w", project_id: "p", talk_id: "t1" }),
    ).toEqual([keys.projectTalks("p")]);
  });

  it("refreshes needs you, conversations, talks, and kept questions for standalone question events", () => {
    for (const kind of [
      "question.updated",
      "question.answered",
      "question.corrected",
      "question.plan_decided",
      "question.asked_back",
      "question.closed",
      "agent.asked",
      "agent.answered",
      "agent.withdrew",
      "agent.messaged",
    ]) {
      expect(staleKeys({ kind, workspace_id: "w", project_id: "p" })).toEqual([
        keys.needsYou("w"),
        keys.conversations("w"),
        ["question"],
        keys.projectTalks("p"),
      ]);
    }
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

  it("loads the inbox and own reports again after a notification", async () => {
    const calls = mockApi({});
    const client = new QueryClient();
    const inbox = keys.notificationList({});
    client.setQueryData(inbox, { items: [], unread: 0 });
    client.setQueryData(keys.kuraReports, []);
    const disconnect = connectLive(client);
    sockets[0]?.onopen?.();
    const data = JSON.stringify({ kind: "notification", workspace_id: "w", issue_id: "i" });
    sockets[0]?.onmessage?.({ data });
    await vi.advanceTimersByTimeAsync(200);
    expect(client.getQueryState(inbox)?.isInvalidated).toBe(true);
    expect(client.getQueryState(keys.kuraReports)?.isInvalidated).toBe(true);
    expect(calls).toHaveLength(0);
    disconnect();
  });

  it("refreshes own reports on a notification without workspace or issue", async () => {
    const calls = mockApi({});
    const client = new QueryClient();
    const inbox = keys.notificationList({});
    client.setQueryData(inbox, { items: [], unread: 0 });
    client.setQueryData(keys.kuraReports, []);
    const disconnect = connectLive(client);
    sockets[0]?.onopen?.();
    sockets[0]?.onmessage?.({ data: JSON.stringify({ kind: "notification" }) });
    await vi.advanceTimersByTimeAsync(200);
    expect(client.getQueryState(inbox)?.isInvalidated).toBe(true);
    expect(client.getQueryState(keys.kuraReports)?.isInvalidated).toBe(true);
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

  it("does not refresh project, sprint, or release counts on comments for uncached issues", async () => {
    const issue = makeDetail({
      ...makeIssue({ id: "i-uncached", updated_at: 100, sprint_id: "s1" }),
      release_ids: ["r1"],
    });
    mockApi({ "GET /issues/i-uncached": issue });
    const client = new QueryClient();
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

  it("skips needs-you, pinned filters, activity, home, and search when the change cannot affect them", async () => {
    const project = makeProject({ statuses: makeProjectDetail().statuses });
    const todo = project.statuses.find((item) => item.category === "todo")?.id ?? "";
    const issue = makeDetail({
      ...makeIssue({
        id: "i2",
        project_id: project.id,
        status_id: todo,
        priority: "medium",
        updated_at: 100,
        waits_for_you: false,
      }),
      release_ids: [],
      links: [],
      urls: [],
      files: [],
    });
    mockApi({ "GET /issues/i2": { ...issue, run_line: "step 2" } });
    const client = new QueryClient();
    client.setQueryData(keys.projects("w"), [project]);
    client.setQueryData(keys.issue(issue.id), issue);
    client.setQueryData(keys.needsYou("w"), { total: 0, items: [], github: [] });
    client.setQueryData(keys.pinnedFilters("w"), [
      {
        id: "f1",
        workspace_id: "w",
        project_id: null,
        owner_id: "u1",
        name: "Urgent",
        query: { priority: "urgent" },
        is_shared: false,
        count: 0,
      },
    ]);
    client.setQueryData(keys.home("w"), {
      week_from: "2026-12-21",
      week_to: "2026-12-27",
      this_week: [],
      next: [],
      activity: [],
    });
    client.setQueryData(keys.activity("w"), { pages: [], pageParams: [] });
    client.setQueryData(keys.search("w", { q: "test" }), []);
    const disconnect = connectLive(client);
    sockets[0]?.onopen?.();
    const data = JSON.stringify({
      kind: "issue.updated",
      workspace_id: "w",
      project_id: issue.project_id,
      issue_id: issue.id,
    });
    sockets[0]?.onmessage?.({ data });
    await vi.advanceTimersByTimeAsync(200);
    expect(client.getQueryState(keys.needsYou("w"))?.isInvalidated).toBe(false);
    expect(client.getQueryState(keys.pinnedFilters("w"))?.isInvalidated).toBe(false);
    expect(client.getQueryState(keys.home("w"))?.isInvalidated).toBe(false);
    expect(client.getQueryState(keys.activity("w"))?.isInvalidated).toBe(false);
    expect(client.getQueryState(keys.search("w", { q: "test" }))?.isInvalidated).toBe(false);
    disconnect();
  });

  it("refreshes needs-you and pinned filters when an issue enters or leaves them", async () => {
    const project = makeProject({ statuses: makeProjectDetail().statuses });
    const todo = project.statuses.find((item) => item.category === "todo")?.id ?? "";
    const issue = makeDetail({
      ...makeIssue({
        id: "i3",
        project_id: project.id,
        status_id: todo,
        priority: "medium",
        updated_at: 100,
        waits_for_you: false,
      }),
      release_ids: [],
      links: [],
      urls: [],
      files: [],
    });
    mockApi({
      "GET /issues/i3": {
        ...issue,
        priority: "urgent",
        waits_for_you: true,
        waits_for: "question",
        waits_since: 200,
        updated_at: 200,
      },
    });
    const client = new QueryClient();
    client.setQueryData(keys.projects("w"), [project]);
    client.setQueryData(keys.issue(issue.id), issue);
    client.setQueryData(keys.needsYou("w"), { total: 0, items: [], github: [] });
    client.setQueryData(keys.pinnedFilters("w"), [
      {
        id: "f1",
        workspace_id: "w",
        project_id: null,
        owner_id: "u1",
        name: "Urgent",
        query: { priority: "urgent" },
        is_shared: false,
        count: 0,
      },
    ]);
    const disconnect = connectLive(client);
    sockets[0]?.onopen?.();
    const data = JSON.stringify({
      kind: "issue.updated",
      workspace_id: "w",
      project_id: issue.project_id,
      issue_id: issue.id,
    });
    sockets[0]?.onmessage?.({ data });
    await vi.advanceTimersByTimeAsync(200);
    expect(client.getQueryState(keys.needsYou("w"))?.isInvalidated).toBe(true);
    expect(client.getQueryState(keys.pinnedFilters("w"))?.isInvalidated).toBe(true);
    expect(client.getQueryState(keys.search("w", { q: "test" }))).toBeUndefined();
    disconnect();
  });

  it("does not put pinned filters into staleKeys on issue.moved", () => {
    const stale = staleKeys({
      kind: "issue.moved",
      workspace_id: "w",
      project_id: "p",
      issue_id: "i",
    });
    expect(stale).not.toContainEqual(keys.pinnedFilters("w"));
  });

  it("refreshes the talk and its messages on talk.changed without job.changed", async () => {
    const calls = mockApi({});
    const client = new QueryClient();
    const talksKey = keys.projectTalks("p");
    const talkKey = keys.projectTalk("p", "lead");
    const msgKey = keys.projectTalkMessages("p", "lead");
    const otherMsgKey = keys.projectTalkMessages("p", "worker");
    client.setQueryData(talksKey, [
      {
        id: "t1",
        project_id: "p",
        agent_id: "lead",
        agent_name: "Lead",
        unread: false,
        open_questions: 0,
        has_setup: true,
        created_at: 1,
        updated_at: 2,
        job: null,
        waiting_for: [],
      },
    ]);
    client.setQueryData(talkKey, { id: "t1", waiting_for: [] });
    client.setQueryData(msgKey, { pages: [[]], pageParams: [undefined] });
    client.setQueryData(otherMsgKey, { pages: [[]], pageParams: [undefined] });
    const disconnect = connectLive(client);
    sockets[0]?.onopen?.();
    sockets[0]?.onmessage?.({
      data: JSON.stringify({
        kind: "talk.changed",
        workspace_id: "w",
        project_id: "p",
        talk_id: "t1",
      }),
    });
    await vi.advanceTimersByTimeAsync(200);
    expect(client.getQueryState(talksKey)?.isInvalidated).toBe(true);
    expect(client.getQueryState(talkKey)?.isInvalidated).toBe(true);
    expect(client.getQueryState(msgKey)?.isInvalidated).toBe(true);
    expect(client.getQueryState(otherMsgKey)?.isInvalidated).toBe(false);
    expect(calls).toHaveLength(0);
    disconnect();
  });

  it("loads an open list of runners again on job.changed", async () => {
    mockApi({ "GET /jobs/j1": { id: "j1", project_id: "p", state: "stopped" } });
    const client = new QueryClient();
    const load = vi.fn(async () => []);
    const close = new QueryObserver(client, { queryKey: keys.runners, queryFn: load }).subscribe(
      () => {},
    );
    await vi.advanceTimersByTimeAsync(0);
    const before = load.mock.calls.length;
    const disconnect = connectLive(client);
    sockets[0]?.onmessage?.({
      data: JSON.stringify({ kind: "job.changed", workspace_id: "w", project_id: "p", id: "j1" }),
    });
    await vi.advanceTimersByTimeAsync(200);
    expect(load.mock.calls.length).toBe(before + 1);
    disconnect();
    close();
  });

  it("refreshes all talks of the project when talk.changed names an uncached talk", async () => {
    mockApi({});
    const client = new QueryClient();
    const talksKey = keys.projectTalks("p");
    const msgKey = keys.projectTalkMessages("p", "lead");
    client.setQueryData(talksKey, []);
    client.setQueryData(msgKey, { pages: [[]], pageParams: [undefined] });
    const disconnect = connectLive(client);
    sockets[0]?.onopen?.();
    sockets[0]?.onmessage?.({
      data: JSON.stringify({
        kind: "talk.changed",
        workspace_id: "w",
        project_id: "p",
        talk_id: "t-new",
      }),
    });
    await vi.advanceTimersByTimeAsync(200);
    expect(client.getQueryState(talksKey)?.isInvalidated).toBe(true);
    expect(client.getQueryState(msgKey)?.isInvalidated).toBe(true);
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

  it("keeps an off-screen list marked stale when one issue changes after a batch", async () => {
    const project = makeProject({ statuses: makeProjectDetail().statuses });
    const backlog = project.statuses.find((item) => item.category === "backlog")?.id ?? "";
    const todo = project.statuses.find((item) => item.category === "todo")?.id ?? "";
    const ids = ["a", "b", "c", "d", "e", "f", "g"];
    const items = ids.map((id, index) =>
      makeIssue({
        id,
        key: `KUR-${index + 1}`,
        project_id: project.id,
        status_id: backlog,
        rank: id,
      }),
    );
    const issueG = makeIssue({
      id: "g",
      key: "KUR-7",
      project_id: project.id,
      status_id: todo,
      rank: "g",
    });
    const freshList: IssueList = {
      items: items.map((item) => ({ ...item, status_id: todo })),
      total: items.length,
    };
    const calls = mockApi({
      "GET /issues/g": makeDetail(issueG),
      "GET /workspaces/w/issues": freshList,
    });
    const client = new QueryClient();
    const list = keys.issueList("w", { project_id: project.id });
    client.setQueryData(keys.projects("w"), [project]);
    vi.setSystemTime(1_000);
    client.setQueryData<IssueList>(list, { items, total: items.length });
    const disconnect = connectLive(client);
    sockets[0]?.onopen?.();

    const say = (id: string) =>
      sockets[0]?.onmessage?.({
        data: JSON.stringify({
          kind: "issue.updated",
          workspace_id: "w",
          project_id: project.id,
          issue_id: id,
        }),
      });
    for (const id of ids.slice(0, 6)) say(id);
    await vi.advanceTimersByTimeAsync(500);
    expect(client.getQueryState(list)?.isInvalidated).toBe(true);
    expect(calls.filter((call) => call.path === "/workspaces/w/issues")).toHaveLength(0);

    vi.setSystemTime(5_000);
    say("g");
    await vi.advanceTimersByTimeAsync(2_000);
    expect(client.getQueryState(list)?.isInvalidated).toBe(true);
    expect(client.getQueryState(list)?.dataUpdatedAt).toBe(1_000);
    expect(calls.filter((call) => call.path === "/workspaces/w/issues")).toHaveLength(0);

    // Opening the list fetches once from the server and clears the mark.
    const close = new QueryObserver(client, {
      queryKey: list,
      queryFn: () => api.get<IssueList>("/workspaces/w/issues"),
    }).subscribe(() => {});
    await vi.advanceTimersByTimeAsync(0);
    expect(calls.filter((call) => call.path === "/workspaces/w/issues")).toHaveLength(1);
    expect(client.getQueryState(list)?.isInvalidated).toBe(false);
    expect(
      client.getQueryData<IssueList>(list)?.items.every((item) => item.status_id === todo),
    ).toBe(true);
    close();
    disconnect();
  });

  it("keeps cached issue details marked stale when a batch is followed by a single update", async () => {
    const project = makeProject({ statuses: makeProjectDetail().statuses });
    const backlog = project.statuses.find((item) => item.category === "backlog")?.id ?? "";
    const todo = project.statuses.find((item) => item.category === "todo")?.id ?? "";
    const child = makeIssue({
      id: "child",
      key: "KUR-10",
      project_id: project.id,
      status_id: backlog,
      parent_id: "parent",
    });
    const parent = makeDetail({
      ...makeIssue({ id: "parent", key: "KUR-9", project_id: project.id, status_id: backlog }),
      children: [child],
    });
    const g = makeDetail({ id: "g", key: "KUR-7", project_id: project.id, status_id: backlog });
    mockApi({
      "GET /issues/child": makeDetail({ ...child, status_id: todo }),
      "GET /issues/g": { ...g, status_id: todo },
    });
    const client = new QueryClient();
    client.setQueryData(keys.projects("w"), [project]);
    vi.setSystemTime(1_000);
    client.setQueryData(keys.issue(parent.id), parent);
    client.setQueryData(keys.issue(g.id), g);
    const disconnect = connectLive(client);
    sockets[0]?.onopen?.();

    const say = (id: string) =>
      sockets[0]?.onmessage?.({
        data: JSON.stringify({
          kind: "issue.updated",
          workspace_id: "w",
          project_id: project.id,
          issue_id: id,
        }),
      });
    for (const id of ["a", "b", "c", "d", "e", "f"]) say(id);
    await vi.advanceTimersByTimeAsync(500);
    expect(client.getQueryState(keys.issue(parent.id))?.isInvalidated).toBe(true);
    expect(client.getQueryState(keys.issue(g.id))?.isInvalidated).toBe(true);

    vi.setSystemTime(5_000);
    say("child");
    say("g");
    await vi.advanceTimersByTimeAsync(2_000);
    expect(client.getQueryState(keys.issue(parent.id))?.isInvalidated).toBe(true);
    expect(client.getQueryState(keys.issue(parent.id))?.dataUpdatedAt).toBe(1_000);
    expect(client.getQueryState(keys.issue(g.id))?.isInvalidated).toBe(true);
    expect(client.getQueryState(keys.issue(g.id))?.dataUpdatedAt).toBe(1_000);
    disconnect();
  });

  it("sends one request for an active invalidated list when written to while loading", async () => {
    const project = makeProject({ statuses: makeProjectDetail().statuses });
    const backlog = project.statuses.find((item) => item.category === "backlog")?.id ?? "";
    const todo = project.statuses.find((item) => item.category === "todo")?.id ?? "";
    const g = makeIssue({ id: "g", key: "KUR-7", project_id: project.id, status_id: backlog });
    const initial: IssueList = { items: [g], total: 1 };
    const refreshed: IssueList = { items: [{ ...g, status_id: todo }], total: 1 };
    let resolveReload = (_list: IssueList) => {};
    const load = vi
      .fn<() => Promise<IssueList>>()
      .mockResolvedValueOnce(initial)
      .mockImplementationOnce(
        () =>
          new Promise<IssueList>((resolve) => {
            resolveReload = resolve;
          }),
      );
    const client = new QueryClient();
    const list = keys.issueList("w", { project_id: project.id });
    client.setQueryData(keys.projects("w"), [project]);
    const close = new QueryObserver(client, { queryKey: list, queryFn: load }).subscribe(() => {});
    await vi.advanceTimersByTimeAsync(0);
    expect(load).toHaveBeenCalledTimes(1);

    const disconnect = connectLive(client);
    sockets[0]?.onopen?.();
    for (const id of ["a", "b", "c", "d", "e", "f"]) {
      sockets[0]?.onmessage?.({
        data: JSON.stringify({
          kind: "issue.updated",
          workspace_id: "w",
          project_id: project.id,
          issue_id: id,
        }),
      });
    }
    await vi.advanceTimersByTimeAsync(500);
    expect(load).toHaveBeenCalledTimes(2);
    expect(client.getQueryState(list)?.isInvalidated).toBe(true);

    // Partial write while loading must keep the mark and trigger no second request.
    applyPatch(client, { id: "g", issue: { status_id: todo }, detail: {} });
    await vi.advanceTimersByTimeAsync(500);
    expect(load).toHaveBeenCalledTimes(2);
    expect(client.getQueryState(list)?.isInvalidated).toBe(true);

    resolveReload(refreshed);
    await vi.advanceTimersByTimeAsync(0);
    expect(load).toHaveBeenCalledTimes(2);
    expect(client.getQueryState(list)?.isInvalidated).toBe(false);
    close();
    disconnect();
  });

  it("does not make a pre-connection list infinitely fresh after one live update", async () => {
    const project = makeProject({ statuses: makeProjectDetail().statuses });
    const issue = makeIssue({ id: "g", project_id: project.id, title: "Old" });
    mockApi({ "GET /issues/g": makeDetail({ ...issue, title: "New" }) });
    const client = new QueryClient();
    const list = keys.issueList("w", { project_id: project.id });
    client.setQueryData(keys.projects("w"), [project]);
    vi.setSystemTime(1_000);
    client.setQueryData<IssueList>(list, { items: [issue], total: 1 });

    vi.setSystemTime(5_000);
    const disconnect = connectLive(client);
    sockets[0]?.onopen?.();

    vi.setSystemTime(8_000);
    sockets[0]?.onmessage?.({
      data: JSON.stringify({
        kind: "issue.updated",
        workspace_id: "w",
        project_id: project.id,
        issue_id: "g",
      }),
    });
    await vi.advanceTimersByTimeAsync(200);
    const query = client.getQueryCache().find({ queryKey: list, exact: true });
    expect(query).toBeDefined();
    expect(client.getQueryData<IssueList>(list)?.items[0]?.title).toBe("New");
    expect(query?.state.dataUpdatedAt).toBe(1_000);
    expect(query ? staleTime(query) : undefined).toBe(30_000);
    disconnect();
  });

  it("keeps open issue and talks marked stale when job.changed patches a job into them", async () => {
    const issue = makeDetail(makeIssue({ id: "i1", project_id: "p" }));
    const talk: ProjectTalk = {
      id: "t1",
      project_id: "p",
      agent_id: "lead",
      agent_name: "Lead",
      unread: true,
      open_questions: 0,
      has_setup: true,
      created_at: 1,
      updated_at: 2,
      job: null,
      waiting_for: [],
    };
    const job = {
      id: "j1",
      project_id: "p",
      issue_id: "i1",
      talk_id: "t1",
      agent_id: "lead",
      state: "running",
      created_at: 10,
    };
    mockApi({ "GET /jobs/j1": job });
    const client = new QueryClient();
    vi.setSystemTime(1_000);
    const talksKey = keys.projectTalks("p");
    const talkKey = keys.projectTalk("p", "lead");
    client.setQueryData(keys.issue("i1"), issue);
    client.setQueryData(talksKey, [talk]);
    client.setQueryData(talkKey, talk);
    await client.invalidateQueries({ refetchType: "none" });

    vi.setSystemTime(5_000);
    const disconnect = connectLive(client);
    sockets[0]?.onopen?.();
    sockets[0]?.onmessage?.({
      data: JSON.stringify({ kind: "job.changed", workspace_id: "w", project_id: "p", id: "j1" }),
    });
    await vi.advanceTimersByTimeAsync(200);
    expect(client.getQueryState(keys.job("j1"))?.isInvalidated).toBe(false);
    expect(client.getQueryData<IssueDetail>(keys.issue("i1"))?.job?.id).toBe("j1");
    expect(client.getQueryState(keys.issue("i1"))?.isInvalidated).toBe(true);
    expect(client.getQueryState(keys.issue("i1"))?.dataUpdatedAt).toBe(1_000);
    expect(client.getQueryData<ProjectTalk[]>(talksKey)?.[0]?.job?.id).toBe("j1");
    expect(client.getQueryState(talksKey)?.isInvalidated).toBe(true);
    expect(client.getQueryState(talksKey)?.dataUpdatedAt).toBe(1_000);
    expect(client.getQueryData<ProjectTalk>(talkKey)?.job?.id).toBe("j1");
    expect(client.getQueryState(talkKey)?.isInvalidated).toBe(true);
    expect(client.getQueryState(talkKey)?.dataUpdatedAt).toBe(1_000);
    disconnect();
  });

  it.each(["live", "applyPatch"] as const)(
    "keeps the mark when unsubscribing after a %s write during a reload",
    async (source) => {
      const project = makeProject({ statuses: makeProjectDetail().statuses });
      const backlog = project.statuses.find((item) => item.category === "backlog")?.id ?? "";
      const todo = project.statuses.find((item) => item.category === "todo")?.id ?? "";
      const ids = ["a", "b", "c", "d", "e", "f", "g"];
      const items = ids.map((id, index) =>
        makeIssue({
          id,
          key: `KUR-${index + 1}`,
          project_id: project.id,
          status_id: backlog,
          rank: id,
        }),
      );
      const issueG = makeIssue({
        id: "g",
        key: "KUR-7",
        project_id: project.id,
        status_id: todo,
        rank: "g",
      });
      const freshList: IssueList = {
        items: items.map((item) => ({ ...item, status_id: todo })),
        total: items.length,
      };
      mockApi({ "GET /issues/g": makeDetail(issueG) });
      const requests: { signal: AbortSignal; resolve: (list: IssueList) => void }[] = [];
      const queryFn = ({ signal }: { signal: AbortSignal }) =>
        new Promise<IssueList>((resolve, reject) => {
          signal.addEventListener("abort", () => reject(signal.reason));
          requests.push({ signal, resolve });
        });
      const client = new QueryClient({ defaultOptions: { queries: { staleTime } } });
      const list = keys.issueList("w", { project_id: project.id });
      client.setQueryData(keys.projects("w"), [project]);
      vi.setSystemTime(1_000);
      const disconnect = connectLive(client);
      sockets[0]?.onopen?.();

      vi.setSystemTime(3_000);
      const close = new QueryObserver(client, { queryKey: list, queryFn }).subscribe(() => {});
      await vi.advanceTimersByTimeAsync(0);
      expect(requests).toHaveLength(1);
      requests[0]?.resolve({ items, total: items.length });
      await vi.advanceTimersByTimeAsync(0);
      expect(client.getQueryState(list)?.dataUpdatedAt).toBe(3_000);

      for (const id of ids.slice(0, 6)) {
        sockets[0]?.onmessage?.({
          data: JSON.stringify({
            kind: "issue.updated",
            workspace_id: "w",
            project_id: project.id,
            issue_id: id,
          }),
        });
      }
      await vi.advanceTimersByTimeAsync(500);
      expect(requests).toHaveLength(2);
      expect(client.getQueryState(list)?.isInvalidated).toBe(true);

      vi.setSystemTime(5_000);
      if (source === "live") {
        sockets[0]?.onmessage?.({
          data: JSON.stringify({
            kind: "issue.updated",
            workspace_id: "w",
            project_id: project.id,
            issue_id: "g",
          }),
        });
        await vi.advanceTimersByTimeAsync(500);
      } else {
        applyPatch(client, { id: "g", issue: { status_id: todo }, detail: {} });
      }
      expect(client.getQueryState(list)?.isInvalidated).toBe(true);
      expect(client.getQueryState(list)?.dataUpdatedAt).toBe(3_000);
      expect(
        client.getQueryData<IssueList>(list)?.items.find((item) => item.id === "g")?.status_id,
      ).toBe(todo);
      expect(requests).toHaveLength(2);

      close();
      expect(requests[1]?.signal.aborted).toBe(true);
      expect(client.getQueryState(list)?.isInvalidated).toBe(true);
      expect(client.getQueryState(list)?.dataUpdatedAt).toBe(3_000);

      const reopen = new QueryObserver(client, { queryKey: list, queryFn }).subscribe(() => {});
      await vi.advanceTimersByTimeAsync(0);
      expect(requests).toHaveLength(3);
      requests[2]?.resolve(freshList);
      await vi.advanceTimersByTimeAsync(0);
      expect(requests).toHaveLength(3);
      expect(client.getQueryState(list)?.isInvalidated).toBe(false);
      expect(
        client.getQueryData<IssueList>(list)?.items.every((item) => item.status_id === todo),
      ).toBe(true);
      reopen();
      disconnect();
    },
  );
});
