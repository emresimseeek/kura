import { act, fireEvent, screen } from "@testing-library/react";
import { toast } from "sonner";
import { afterEach, expect, it, vi } from "vitest";
import { t } from "@/i18n";
import { mockApi, problem } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { keys } from "./keys";
import { useUnreadCount } from "./notifications";
import { inboxQuery, useInbox, useMarkRead } from "./planning";
import type { Notification, NotificationList } from "./types";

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
