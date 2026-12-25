import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { useBulkIssues, useUpdateIssue } from "@/api/issues";
import { canUndo, takeChange } from "@/api/last-change";
import { limits } from "@/api/limits";
import type { BulkResult, Undone } from "@/api/types";
import {
  instance,
  makeAccount,
  makeDetail,
  makeProject,
  makeProjectDetail,
  makeWorkspace,
} from "@/test/fixtures";
import { type ApiCall, mockApi, undoable } from "@/test/mock-api";
import { renderApp, renderWithClient } from "@/test/render";

const shell = {
  "GET /instance": instance,
  "GET /me": makeAccount(),
  "GET /me/notifications": { unread: 0, items: [] },
  "GET /workspaces": [makeWorkspace()],
  "GET /workspaces/workspace-1/projects": [makeProject()],
  "GET /workspaces/workspace-1/people": [{ id: "user-2", name: "Deniz" }],
  "GET /projects/project-1": makeProjectDetail(),
};

const changedAll = ({ body }: ApiCall): BulkResult => ({
  changed: (body as { ids: string[] }).ids.length,
  failed: [],
});

/** Changes issues from outside of the app, whose key then takes it back. */
function Change({ ids }: { ids: string[] }) {
  const bulk = useBulkIssues();
  const update = useUpdateIssue();
  const run = () => {
    if (ids.length > 1) bulk.mutate({ ids, change: { priority: "high" } });
    else for (const id of ids) update.mutate({ id, status_id: "status-done" });
  };
  return (
    <button type="button" onClick={run}>
      Change
    </button>
  );
}

async function openApp(undone: Undone, more: Parameters<typeof mockApi>[0] = {}) {
  const calls = mockApi({ ...shell, "POST /undo": undone, ...more });
  renderApp("/w/acme/inbox");
  await screen.findByRole("button", { name: /^Switch workspace/ });
  const sent = () => calls.filter(({ path }) => path === "/undo").map(({ body }) => body);
  return { sent };
}

async function change(...ids: string[]) {
  renderWithClient(<Change ids={ids} />);
  fireEvent.click(screen.getByRole("button", { name: "Change" }));
  await waitFor(() => expect(canUndo()).toBe(true));
}

const press = (on: Element = document.body) =>
  act(async () => {
    fireEvent.keyDown(on, { key: "z", ctrlKey: true });
  });

const nothing: Undone = { changed: [], skipped: [] };

beforeEach(async () => {
  await takeChange();
});

it("takes the last change back with the key, but not inside a text field", async () => {
  const { sent } = await openApp(
    { changed: [{ id: "issue-1", key: "WEB-1", fields: ["status_id"] }], skipped: [] },
    {
      "PATCH /issues/issue-1": undoable("a", makeDetail({ status_id: "status-done" })),
      "GET /issues/issue-1": makeDetail(),
    },
  );
  await change("issue-1");
  const field = document.body.appendChild(document.createElement("textarea"));
  field.focus();
  await press(field);
  field.remove();
  expect(sent()).toEqual([]);

  await press();
  expect(await screen.findByText("WEB-1 has the status Todo again")).toBeInTheDocument();
  expect(sent()).toEqual([{ action_ids: ["a"] }]);

  await press();
  expect(sent()).toHaveLength(1);
});

it("takes all parts of one selection back together, and offers that by itself", async () => {
  let parts = 0;
  const { sent } = await openApp(nothing, {
    "POST /issues/bulk": (call: ApiCall) => {
      parts += 1;
      return undoable(`part-${parts}`, changedAll(call));
    },
  });
  const ids = Array.from({ length: limits.bulkIssues + 1 }, (_, index) => `issue-${index}`);
  await change(...ids);
  expect(await screen.findByText(`${ids.length} issues changed`)).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Undo" }));
  await waitFor(() => expect(sent()).toEqual([{ action_ids: ["part-1", "part-2"] }]));
  // The message goes a moment after its button was used. Ending before that leaves its timer behind.
  await waitFor(() => expect(screen.queryByText(`${ids.length} issues changed`)).toBeNull());
});

it("says which issues stay as they are, and why", async () => {
  await openApp(
    {
      changed: [
        { id: "1", key: "WEB-1", fields: ["priority"] },
        { id: "2", key: "WEB-2", fields: ["priority"] },
      ],
      skipped: [
        { id: "3", key: "WEB-3", field: "priority", reason: "changed", by: "user-2" },
        { id: "", key: "", field: "priority", reason: "no_access", by: null },
      ],
    },
    { "POST /issues/bulk": (call: ApiCall) => undoable("a", changedAll(call)) },
  );
  await change("1", "2", "3", "4");
  await press();
  expect(await screen.findByText("2 of 4 changed back")).toBeInTheDocument();
  expect(screen.getByText("WEB-3: changed by Deniz since")).toBeInTheDocument();
  expect(screen.getByText("One issue: you can no longer change it")).toBeInTheDocument();
});
