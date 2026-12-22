import { QueryClient } from "@tanstack/react-query";
import { keys } from "./keys";
import { connectLive, reconnectDelay, staleKeys } from "./live";

describe("reconnectDelay", () => {
  it("grows, stays below a limit and is spread out", () => {
    expect([0, 1, 2, 10].map((attempt) => reconnectDelay(attempt, 1))).toEqual([
      1_000, 2_000, 4_000, 30_000,
    ]);
    expect(reconnectDelay(2, 0)).toBe(2_000);
  });
});

describe("staleKeys", () => {
  it("covers lists and open issues when an issue changes", () => {
    const stale = staleKeys({
      kind: "issue.updated",
      workspace_id: "w",
      project_id: "p",
      issue_id: "i",
    });
    expect(stale).toContainEqual(keys.issues("w"));
    expect(stale).toContainEqual(["issue"]);
    expect(stale).toContainEqual(keys.project("p"));
    expect(stale).not.toContainEqual(["pages"]);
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

  beforeEach(() => {
    sockets.length = 0;
    vi.useFakeTimers();
    vi.stubGlobal("WebSocket", FakeSocket);
  });
  afterEach(() => vi.useRealTimers());

  it("refetches matching queries once for a burst of messages", () => {
    const client = new QueryClient();
    const invalidate = vi.spyOn(client, "invalidateQueries");
    const disconnect = connectLive(client);
    expect(sockets[0]?.url.pathname).toBe("/api/v1/live");
    sockets[0]?.onopen?.();
    expect(invalidate).not.toHaveBeenCalled();

    const data = JSON.stringify({ kind: "issue.updated", workspace_id: "w", issue_id: "i" });
    sockets[0]?.onmessage?.({ data });
    sockets[0]?.onmessage?.({ data });
    vi.advanceTimersByTime(200);
    const issueLists = invalidate.mock.calls.filter(
      ([filter]) => JSON.stringify(filter?.queryKey) === JSON.stringify(keys.issues("w")),
    );
    expect(issueLists).toHaveLength(1);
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
