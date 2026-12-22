import { QueryClient } from "@tanstack/react-query";
import { makeAccount } from "@/test/fixtures";
import { keys } from "./keys";
import {
  followSession,
  markedAccount,
  sessionExpired,
  sessionLeft,
  sessionStarted,
} from "./session";
import { isStored } from "./stored";

const stored = (queryKey: readonly unknown[], data: unknown = {}) => {
  const client = new QueryClient();
  client.setQueryData(queryKey, data);
  const query = client.getQueryCache().find({ queryKey });
  return query ? isStored(query) : false;
};

describe("isStored", () => {
  it("keeps what the screens show", () => {
    expect(stored(keys.account)).toBe(true);
    expect(stored(keys.projects("w"))).toBe(true);
    expect(stored(keys.issueList("w", { project_id: "p" }), { items: [], total: 0 })).toBe(true);
    expect(stored(keys.issueComments("i"))).toBe(true);
  });

  it.each([
    keys.sessions,
    keys.apiKeys,
    keys.apiKeyCalls("k"),
    keys.calendarFeed,
    keys.ownInvitations,
    keys.invitation("token"),
    keys.invitations("w"),
    keys.adminUsers,
    keys.adminSettings,
    keys.search("w", { q: "text" }),
    keys.pageRevisions("p"),
    ["something", "new"],
  ])("does not keep %j", (...key) => {
    expect(stored(key)).toBe(false);
  });
});

describe("the session", () => {
  it("is known until it ends", async () => {
    sessionStarted("a");
    expect(markedAccount()).toBe("a");
    sessionExpired();
    expect(markedAccount()).toBeNull();
    sessionStarted("b");
    await sessionLeft();
    expect(markedAccount()).toBeNull();
  });

  it("ends in the other tabs too", () => {
    const client = new QueryClient();
    client.setQueryData(keys.account, makeAccount({ id: "a" }));
    const handlers = { onSignedOut: vi.fn(), onExpired: vi.fn(), onOther: vi.fn() };
    followSession(client, handlers);
    const say = (newValue: string) =>
      window.dispatchEvent(new StorageEvent("storage", { key: "kura.account", newValue }));
    say("a");
    expect(handlers.onOther).not.toHaveBeenCalled();
    say("b");
    expect(handlers.onOther).toHaveBeenCalledOnce();
    say("signed-out");
    expect(handlers.onSignedOut).toHaveBeenCalledOnce();
    say("expired");
    expect(handlers.onExpired).toHaveBeenCalledOnce();
  });
});
