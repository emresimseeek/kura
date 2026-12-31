import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { makeDetail, makeIssue } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { setLive } from "./freshness";
import { useAnswerQuestion, useUpdateIssue } from "./issues";
import { keys } from "./keys";
import type { IssueList } from "./types";

afterEach(() => {
  setLive(false);
  vi.useRealTimers();
  vi.restoreAllMocks();
});

function Answer() {
  const answer = useAnswerQuestion();
  return (
    <button type="button" onClick={() => answer.mutate({ id: "q", answer: "Yes" })}>
      Yes
    </button>
  );
}

it("loads the list again when somebody else has answered first", async () => {
  const refused = {
    status: 409,
    code: "wrong_state",
    detail: "The question has an answer already",
  };
  vi.stubGlobal("fetch", async () => new Response(JSON.stringify(refused), { status: 409 }));
  const { queryClient } = renderWithClient(<Answer />);
  queryClient.setQueryData(keys.needsYou("w"), { total: 1, items: [] });
  fireEvent.click(screen.getByRole("button", { name: "Yes" }));
  await waitFor(() =>
    expect(queryClient.getQueryState(keys.needsYou("w"))?.isInvalidated).toBe(true),
  );
});

function Rename() {
  const update = useUpdateIssue();
  return (
    <button type="button" onClick={() => update.mutate({ id: "i1", title: "New" })}>
      Rename
    </button>
  );
}

it("keeps invalidated list and open issue marked after an own edit while live is open", async () => {
  vi.useFakeTimers();
  vi.setSystemTime(1_000);
  const issue = makeIssue({ id: "i1", title: "Old" });
  const detail = makeDetail({ ...issue, title: "New" });
  let resolvePatch = (_value: unknown) => {};
  mockApi({
    "PATCH /issues/i1": () =>
      new Promise((resolve) => {
        resolvePatch = resolve;
      }),
  });
  const { queryClient } = renderWithClient(<Rename />);
  const list = keys.issueList("w", { project_id: issue.project_id });
  queryClient.setQueryData<IssueList>(list, { items: [issue], total: 1 });
  queryClient.setQueryData(keys.issue(issue.id), makeDetail(issue));
  await queryClient.invalidateQueries({ refetchType: "none" });
  setLive(true);
  vi.setSystemTime(5_000);

  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Rename" }));
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(queryClient.getQueryData<IssueList>(list)?.items[0]?.title).toBe("New");
  expect(queryClient.getQueryState(list)?.isInvalidated).toBe(true);
  expect(queryClient.getQueryState(list)?.dataUpdatedAt).toBe(1_000);
  expect(queryClient.getQueryState(keys.issue(issue.id))?.isInvalidated).toBe(true);
  expect(queryClient.getQueryState(keys.issue(issue.id))?.dataUpdatedAt).toBe(1_000);

  await act(async () => {
    resolvePatch(detail);
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(queryClient.getQueryState(list)?.isInvalidated).toBe(true);
  expect(queryClient.getQueryState(list)?.dataUpdatedAt).toBe(1_000);
  expect(queryClient.getQueryState(keys.issue(issue.id))?.isInvalidated).toBe(true);
  expect(queryClient.getQueryState(keys.issue(issue.id))?.dataUpdatedAt).toBe(1_000);
});
