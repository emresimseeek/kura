import { QueryObserver } from "@tanstack/react-query";
import { act, fireEvent, screen } from "@testing-library/react";
import { toast } from "sonner";
import { afterEach, expect, it, vi } from "vitest";
import { t } from "@/i18n";
import { getLook, setLook } from "@/lib/theme";
import { makeAccount } from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { useChangeLook, useSaveNotificationSettings } from "./account";
import { useDeleteAutomation } from "./automations";
import { useDeleteErrorSource, useErrorSources, useUpdateErrorSource } from "./error-sources";
import { usePinFilter, useWatch } from "./issues";
import { keys } from "./keys";
import { useUnreadCount } from "./notifications";
import { inboxQuery, useInbox, useMarkRead } from "./planning";
import { useUpdateProject } from "./projects";
import { patchQueryData } from "./query-client";
import { useRequireDates, useSwitchWorkspaceStandards } from "./standards";
import type {
  Account,
  Automation,
  ErrorSource,
  IssueDetail,
  Notification,
  NotificationList,
  NotificationSettings,
  PinnedFilter,
  ProjectDetail,
  SavedFilter,
  Workspace,
} from "./types";

const notice: Notification = {
  id: "n-1",
  event: {
    id: "e-1",
    workspace_id: "workspace-1",
    project_id: null,
    issue_id: null,
    page_id: null,
    actor_id: null,
    via: "system",
    kind: "mentioned",
    field: "",
    old_value: null,
    new_value: null,
    created_at: 1,
  },
  actor: null,
  title: "Review change",
  read_at: null,
  created_at: 1,
};

function InboxRow() {
  const unread = useUnreadCount();
  const inbox = useInbox({ unread: false });
  const mark = useMarkRead();
  const item = inbox.data?.pages[0]?.items[0];
  return (
    <div>
      <span data-testid="unread">{unread}</span>
      <span data-testid="state">{item?.read_at === null ? "unread" : "read"}</span>
      <button type="button" onClick={() => mark.mutate({ ids: [notice.id], read: true })}>
        Mark as read
      </button>
    </div>
  );
}

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

it("updates at once and rolls back with a message when the server refuses", async () => {
  vi.useFakeTimers();
  const toastError = vi.spyOn(toast, "error");
  let refuse = (_value: unknown) => {};
  mockApi({
    // Keep follow-up refetches pending so rollback comes strictly from the optimistic restore.
    "GET /me/notifications": () => new Promise(() => {}),
    "POST /me/notifications/read": () =>
      new Promise((resolve) => {
        refuse = resolve;
      }),
  });

  const { queryClient } = renderWithClient(<InboxRow />);
  const initial: NotificationList = {
    unread: 2,
    unread_by_workspace: { "workspace-1": 2 },
    unread_system: 0,
    items: [notice],
  };
  await act(async () => {
    queryClient.setQueryData(keys.unreadCount, { ...initial, items: [notice] });
    queryClient.setQueryData(inboxQuery({ unread: false }).queryKey, {
      pages: [initial],
      pageParams: [""],
    });
    await vi.advanceTimersByTimeAsync(0);
  });

  expect(screen.getByTestId("unread")).toHaveTextContent("2");
  expect(screen.getByTestId("state")).toHaveTextContent("unread");

  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Mark as read" }));
    await vi.advanceTimersByTimeAsync(0);
  });

  expect(screen.getByTestId("unread")).toHaveTextContent("1");
  expect(screen.getByTestId("state")).toHaveTextContent("read");

  await act(async () => {
    refuse(problem(403, "forbidden"));
    await vi.advanceTimersByTimeAsync(150);
  });

  expect(screen.getByTestId("unread")).toHaveTextContent("2");
  expect(screen.getByTestId("state")).toHaveTextContent("unread");
  expect(toastError).toHaveBeenCalledWith(t("common.error.forbidden"));
});

function WatchButton({ issueId }: { issueId: string }) {
  const watch = useWatch(issueId);
  return (
    <button type="button" onClick={() => watch.mutate(true)}>
      Watch
    </button>
  );
}

it("preserves outside manual writes when useWatch settles or rolls back", async () => {
  vi.useFakeTimers();
  let answerWatch = (_value: unknown) => {};
  mockApi({
    "GET /issues/i-1": () => new Promise(() => {}),
    "PUT /issues/i-1/watch": () =>
      new Promise((resolve) => {
        answerWatch = resolve;
      }),
  });

  const detail = {
    id: "i-1",
    key: "WEB-1",
    status_id: "todo",
    watching: false,
    children: [],
    parent: null,
    links: [],
  } as unknown as IssueDetail;

  const { queryClient, unmount } = renderWithClient(<WatchButton issueId="i-1" />);
  queryClient.setQueryData(keys.issue("i-1"), detail);

  // Order A: watch clicked first, then status changes outside this scope, then a stale manual
  // write brings back watching: false, then watch is refused.
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Watch" }));
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(queryClient.getQueryData<IssueDetail>(keys.issue("i-1"))?.watching).toBe(true);

  await act(async () => {
    queryClient.setQueryData<IssueDetail>(
      keys.issue("i-1"),
      (old) => old && { ...old, status_id: "done" },
    );
    queryClient.setQueryData<IssueDetail>(
      keys.issue("i-1"),
      (old) => old && { ...old, title: "Updated", watching: false },
    );
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(queryClient.getQueryData<IssueDetail>(keys.issue("i-1"))).toMatchObject({
    status_id: "done",
    title: "Updated",
    watching: true,
  });

  await act(async () => {
    answerWatch(problem(403, "forbidden"));
    await vi.advanceTimersByTimeAsync(150);
  });
  expect(queryClient.getQueryData<IssueDetail>(keys.issue("i-1"))).toMatchObject({
    status_id: "done",
    title: "Updated",
    watching: false,
  });

  // Order B: status changed optimistically before watch, then status reverts before watch succeeds.
  await act(async () => {
    queryClient.setQueryData<IssueDetail>(
      keys.issue("i-1"),
      (old) => old && { ...old, status_id: "in-progress" },
    );
    fireEvent.click(screen.getByRole("button", { name: "Watch" }));
    await vi.advanceTimersByTimeAsync(0);
  });
  await act(async () => {
    queryClient.setQueryData<IssueDetail>(
      keys.issue("i-1"),
      (old) => old && { ...old, status_id: "todo" },
    );
    await vi.advanceTimersByTimeAsync(0);
  });
  await act(async () => {
    answerWatch(new Response(null, { status: 204 }));
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(queryClient.getQueryData<IssueDetail>(keys.issue("i-1"))).toMatchObject({
    status_id: "todo",
    watching: true,
  });
  unmount();
});

function ErrorSourceControls({ projectId }: { projectId: string }) {
  useErrorSources(projectId);
  const update = useUpdateErrorSource(projectId);
  const remove = useDeleteErrorSource(projectId);
  return (
    <div>
      <button type="button" onClick={() => update.mutate({ id: "a", input: { enabled: false } })}>
        Toggle A
      </button>
      <button type="button" onClick={() => remove.mutate("b")}>
        Delete B
      </button>
    </div>
  );
}

it("keeps deleted error sources removed and invalidates when a toggle settles", async () => {
  vi.useFakeTimers();
  let answerToggle = (_value: unknown) => {};
  let listGets = 0;
  const srcA = {
    id: "a",
    project_id: "p-1",
    name: "A",
    enabled: true,
    max_per_hour: 10,
    token_prefix: "tok",
    last_used_at: null,
    dropped_note: null,
    created_at: 1,
  } as unknown as ErrorSource;
  const srcB = { ...srcA, id: "b", name: "B" } as unknown as ErrorSource;

  mockApi({
    // Hold refetches pending so the cache state proves the answer itself keeps B deleted.
    "GET /projects/p-1/error-sources": () => {
      listGets += 1;
      return new Promise(() => {});
    },
    "PATCH /error-sources/a": () =>
      new Promise((resolve) => {
        answerToggle = resolve;
      }),
    "DELETE /error-sources/b": () => new Response(null, { status: 204 }),
  });

  const { queryClient } = renderWithClient(<ErrorSourceControls projectId="p-1" />);
  await act(async () => {
    queryClient.setQueryData(keys.projectErrorSources("p-1"), [srcA, srcB]);
    await vi.advanceTimersByTimeAsync(0);
  });
  const getsBefore = listGets;

  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Toggle A" }));
    fireEvent.click(screen.getByRole("button", { name: "Delete B" }));
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(
    queryClient.getQueryData<ErrorSource[]>(keys.projectErrorSources("p-1"))?.map((s) => s.id),
  ).toEqual(["a"]);

  await act(async () => {
    answerToggle({ ...srcA, enabled: false });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(queryClient.getQueryData<ErrorSource[]>(keys.projectErrorSources("p-1"))).toEqual([
    { ...srcA, enabled: false },
  ]);
  expect(listGets).toBeGreaterThan(getsBefore);
});

function SilentCheckButtons() {
  const notifications = useSaveNotificationSettings();
  const dates = useRequireDates("p-1");
  const standards = useSwitchWorkspaceStandards("w-1");
  return (
    <div>
      <button type="button" onClick={() => notifications.mutate({ email: true })}>
        Toggle email
      </button>
      <button type="button" onClick={() => dates.mutate(true)}>
        Require dates
      </button>
      <button type="button" onClick={() => standards.mutate(false)}>
        Disable standards
      </button>
    </div>
  );
}

it("shows refusal toasts for notification, dates, and workspace standards switches", async () => {
  vi.useFakeTimers();
  const toastError = vi.spyOn(toast, "error");
  mockApi({
    "PATCH /me/notification-settings": () => problem(403, "forbidden"),
    "PUT /projects/p-1/standards/dates": () => problem(403, "forbidden"),
    "PATCH /workspaces/w-1": () => problem(403, "forbidden"),
    "GET /me/notification-settings": () => new Promise(() => {}),
    "GET /projects/p-1": () => new Promise(() => {}),
    "GET /projects/p-1/standards": () => new Promise(() => {}),
    "GET /workspaces": () => new Promise(() => {}),
  });

  const { queryClient } = renderWithClient(<SilentCheckButtons />);
  queryClient.setQueryData(keys.notificationSettings, {
    email: false,
    due_reminder_minutes: 60,
    kinds: [],
    workspaces: [],
  } as unknown as NotificationSettings);
  queryClient.setQueryData(keys.project("p-1"), {
    id: "p-1",
    workspace_id: "w-1",
    dates: "inherit",
    dates_from: null,
  } as unknown as ProjectDetail);
  queryClient.setQueryData(keys.workspaces, [
    { id: "w-1", standards_enabled: true, dates_from: null },
  ] as unknown as Workspace[]);

  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Toggle email" }));
    fireEvent.click(screen.getByRole("button", { name: "Require dates" }));
    fireEvent.click(screen.getByRole("button", { name: "Disable standards" }));
    await vi.advanceTimersByTimeAsync(150);
  });

  expect(queryClient.getQueryData<NotificationSettings>(keys.notificationSettings)?.email).toBe(
    false,
  );
  expect(queryClient.getQueryData<ProjectDetail>(keys.project("p-1"))?.dates_from).toBeNull();
  expect(queryClient.getQueryData<Workspace[]>(keys.workspaces)?.[0]?.standards_enabled).toBe(true);
  expect(toastError).toHaveBeenCalledTimes(3);
  expect(toastError).toHaveBeenCalledWith(t("common.error.forbidden"));
});

function KeepaliveButtons() {
  const dates = useRequireDates("p-1");
  const watch = useWatch("i-1");
  const project = useUpdateProject("p-1");
  return (
    <div>
      <button type="button" onClick={() => dates.mutate(true)}>
        Require dates
      </button>
      <button type="button" onClick={() => watch.mutate(true)}>
        Watch issue
      </button>
      <button type="button" onClick={() => project.mutate({ agent_text: "a".repeat(17 * 1024) })}>
        Save long text
      </button>
    </div>
  );
}

it("sends small optimistic writes with keepalive and leaves large writes as normal requests", async () => {
  vi.useFakeTimers();
  const calls = mockApi({
    "PUT /projects/p-1/standards/dates": [],
    "PUT /issues/i-1/watch": undefined,
    "PATCH /projects/p-1": { id: "p-1", workspace_id: "w-1", types: [] },
    "GET /projects/p-1": () => new Promise(() => {}),
    "GET /projects/p-1/standards": () => new Promise(() => {}),
  });

  renderWithClient(<KeepaliveButtons />);
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Require dates" }));
    fireEvent.click(screen.getByRole("button", { name: "Watch issue" }));
    fireEvent.click(screen.getByRole("button", { name: "Save long text" }));
    await vi.advanceTimersByTimeAsync(0);
  });

  const datesCall = calls.find((call) => call.path === "/projects/p-1/standards/dates");
  const watchCall = calls.find((call) => call.path === "/issues/i-1/watch");
  const longCall = calls.find((call) => call.method === "PATCH" && call.path === "/projects/p-1");
  expect(datesCall?.keepalive).toBe(true);
  expect(watchCall?.keepalive).toBe(true);
  expect(longCall?.keepalive).toBeUndefined();
});

it("keeps invalidation mark and dataUpdatedAt across optimistic write, cancel, and refusal", async () => {
  vi.useFakeTimers();
  vi.setSystemTime(1_000);
  let refuseWatch = (_value: unknown) => {};
  mockApi({
    // Hold refetches pending so rollback and cancellation state come from the optimistic layer.
    "GET /issues/i-1": () => new Promise(() => {}),
    "PUT /issues/i-1/watch": () =>
      new Promise((resolve) => {
        refuseWatch = resolve;
      }),
  });
  const detail = {
    id: "i-1",
    key: "WEB-1",
    status_id: "todo",
    watching: false,
    children: [],
    parent: null,
    links: [],
  } as unknown as IssueDetail;
  const { queryClient } = renderWithClient(<WatchButton issueId="i-1" />);
  const key = keys.issue("i-1");
  queryClient.setQueryData(key, detail);
  await queryClient.invalidateQueries({ queryKey: key, exact: true, refetchType: "none" });
  // Start a background fetch and run a partial write so Query's #revertState records isInvalidated: false.
  const pendingFetch = queryClient.prefetchQuery({
    queryKey: key,
    queryFn: () => new Promise<IssueDetail>(() => {}),
  });
  vi.setSystemTime(5_000);
  patchQueryData<IssueDetail>(queryClient, key, (old) => old && { ...old, title: "Patched" });
  expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true);
  expect(queryClient.getQueryState(key)?.dataUpdatedAt).toBe(1_000);

  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Watch" }));
    await vi.advanceTimersByTimeAsync(0);
  });
  await pendingFetch;
  expect(queryClient.getQueryData<IssueDetail>(key)?.watching).toBe(true);
  expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true);
  expect(queryClient.getQueryState(key)?.dataUpdatedAt).toBe(1_000);

  await act(async () => {
    refuseWatch(problem(403, "forbidden"));
    await vi.advanceTimersByTimeAsync(150);
  });
  expect(queryClient.getQueryData<IssueDetail>(key)?.watching).toBe(false);
  expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true);
  expect(queryClient.getQueryState(key)?.dataUpdatedAt).toBe(1_000);
});

function PinButton() {
  const pin = usePinFilter("w-1");
  return (
    <button type="button" onClick={() => pin.mutate({ id: "f-2" })}>
      Pin
    </button>
  );
}

it("keeps pinned filters marked stale on optimistic pin and rollback", async () => {
  vi.useFakeTimers();
  vi.setSystemTime(1_000);
  let refusePin = (_value: unknown) => {};
  mockApi({
    "GET /workspaces/w-1/pinned-filters": () => new Promise(() => {}),
    "PUT /filters/f-2/pin": () =>
      new Promise((resolve) => {
        refusePin = resolve;
      }),
  });
  const saved: SavedFilter = {
    id: "f-2",
    workspace_id: "w-1",
    project_id: null,
    owner_id: "u-1",
    name: "Second",
    query: {},
    is_shared: false,
  };
  const pinned: PinnedFilter = { ...saved, id: "f-1", name: "First", count: 3 };
  const { queryClient } = renderWithClient(<PinButton />);
  const pinKey = keys.pinnedFilters("w-1");
  queryClient.setQueryData(keys.filters("w-1"), [saved]);
  queryClient.setQueryData(pinKey, [pinned]);
  await queryClient.invalidateQueries({ queryKey: pinKey, exact: true, refetchType: "none" });
  vi.setSystemTime(5_000);

  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Pin" }));
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(queryClient.getQueryData<PinnedFilter[]>(pinKey)?.map((item) => item.id)).toEqual([
    "f-1",
    "f-2",
  ]);
  expect(queryClient.getQueryState(pinKey)?.isInvalidated).toBe(true);
  expect(queryClient.getQueryState(pinKey)?.dataUpdatedAt).toBe(1_000);

  await act(async () => {
    refusePin(problem(403, "forbidden"));
    await vi.advanceTimersByTimeAsync(150);
  });
  expect(queryClient.getQueryData<PinnedFilter[]>(pinKey)?.map((item) => item.id)).toEqual(["f-1"]);
  expect(queryClient.getQueryState(pinKey)?.isInvalidated).toBe(true);
  expect(queryClient.getQueryState(pinKey)?.dataUpdatedAt).toBe(1_000);
});

function LookButton() {
  const changeLook = useChangeLook();
  return (
    <button type="button" onClick={() => changeLook({ mode: "dark" })}>
      Dark
    </button>
  );
}

it("keeps account marked stale when useChangeLook cancels a reverted reload", async () => {
  vi.useFakeTimers();
  vi.setSystemTime(1_000);
  const previousLook = getLook();
  mockApi({ "PATCH /me": () => problem(403, "forbidden") });
  const { queryClient } = renderWithClient(<LookButton />);
  let aborted = false;
  let close = () => {};
  try {
    queryClient.setQueryData(
      keys.account,
      makeAccount({ theme_mode: "light", show_github_star: true }),
    );
    await queryClient.invalidateQueries({
      queryKey: keys.account,
      exact: true,
      refetchType: "none",
    });
    close = new QueryObserver(queryClient, {
      queryKey: keys.account,
      queryFn: ({ signal }) =>
        new Promise<Account>((_resolve, reject) => {
          signal.addEventListener("abort", () => {
            aborted = true;
            reject(signal.reason);
          });
        }),
    }).subscribe(() => {});
    await vi.advanceTimersByTimeAsync(0);
    vi.setSystemTime(5_000);
    // Partial write updates #revertState to isInvalidated: false while keeping the mark.
    patchQueryData<Account>(
      queryClient,
      keys.account,
      (old) => old && { ...old, show_github_star: false },
    );
    expect(queryClient.getQueryState(keys.account)?.isInvalidated).toBe(true);

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Dark" }));
      await vi.advanceTimersByTimeAsync(150);
    });
    expect(aborted).toBe(true);
    expect(queryClient.getQueryState(keys.account)?.isInvalidated).toBe(true);
    expect(queryClient.getQueryState(keys.account)?.dataUpdatedAt).toBe(1_000);
  } finally {
    close();
    setLook(previousLook);
  }
});

function DeleteAutomationButton({ projectId, id }: { projectId: string; id: string }) {
  const remove = useDeleteAutomation(projectId);
  return (
    <button type="button" onClick={() => remove.mutate(id)}>
      Delete rule
    </button>
  );
}

it("keeps an off-screen marked automation list stale on delete", async () => {
  vi.useFakeTimers();
  vi.setSystemTime(1_000);
  const calls = mockApi({
    "DELETE /projects/p-1/automations/rule-1": () => new Response(null, { status: 204 }),
  });
  const ruleA: Automation = {
    id: "rule-1",
    project_id: "p-1",
    name: "First",
    enabled: true,
    trigger: { on: "issue.created" },
    condition: {},
    actions: [{ do: "comment", text: "One" }],
    after_rules: false,
    max_per_hour: 60,
    runs_as: "u-1",
    runs_as_time_zone: null,
    created_by: "u-1",
    off_reason: null,
    failures: 0,
    next_run_at: null,
    last_run_at: null,
    revision: 1,
    created_at: 1,
    updated_at: 1,
  };
  const ruleB: Automation = { ...ruleA, id: "rule-2", name: "Second" };
  const { queryClient } = renderWithClient(<DeleteAutomationButton projectId="p-1" id="rule-1" />);
  const listKey = keys.automations("p-1");
  const ruleKey = keys.automation("p-1", "rule-1");
  queryClient.setQueryData(listKey, [ruleA, ruleB]);
  queryClient.setQueryData(ruleKey, ruleA);
  await queryClient.invalidateQueries({ queryKey: listKey, exact: true, refetchType: "none" });
  vi.setSystemTime(5_000);

  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Delete rule" }));
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(queryClient.getQueryData<Automation[]>(listKey)).toEqual([ruleB]);
  expect(queryClient.getQueryState(ruleKey)).toBeUndefined();
  expect(queryClient.getQueryState(listKey)?.isInvalidated).toBe(true);
  expect(queryClient.getQueryState(listKey)?.dataUpdatedAt).toBe(1_000);
  expect(calls.filter((call) => call.method === "GET")).toHaveLength(0);
});
