import { act, renderHook, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { keys } from "@/api/keys";
import type { GitBox, GitBoxIssue, GitComment } from "@/api/types";
import {
  instance,
  makeAccount,
  makeProject,
  makeProjectDetail,
  makeWorkspace,
} from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderApp } from "@/test/render";
import { follow, placeOf, type Reading, read, useSettled } from "./reading";

const comment = (id: string, values: Partial<GitComment> = {}): GitComment => ({
  id,
  url: "https://github.com/nova-works/rocket/issues/1#issuecomment-1",
  body: `Words of ${id}`,
  revision: 1,
  author: "sam",
  bot: false,
  place: "waiting",
  comment_id: null,
  created_at: 1,
  changed_at: 1,
  ...values,
});

const issue = (id: string, values: Partial<GitBoxIssue> = {}): GitBoxIssue => ({
  id,
  repo: "nova-works/rocket",
  number: 1,
  url: "https://github.com/nova-works/rocket/issues/1",
  title: `Title of ${id}`,
  body: "",
  revision: 1,
  author: "sam",
  bot: false,
  labels: [],
  state: "open",
  place: "waiting",
  comments: [],
  more_comments: false,
  decided_by: null,
  decided_at: null,
  created_at: 1,
  changed_at: 1,
  ...values,
});

const [a, b, c, late] = [issue("a"), issue("b"), issue("c"), issue("late")];

describe("follow", () => {
  const idOf = (reading: Reading | undefined) => reading?.issue.id;

  it("begins with the first one and stays there when others come in above it", () => {
    const first = follow(undefined, "v", [a, b]);
    expect(idOf(first)).toBe("a");
    const then = follow(first, "v", [late, a, b]);
    expect(idOf(then)).toBe("a");
    expect(then && placeOf(then, [late, a, b])).toBe(1);
    expect(follow(then, "v", [late, a, b])).toBe(then);
  });

  it("goes on to the one below after a decision, whatever came in above", () => {
    const reading = { ...read("v", b, [a, b, c]), done: true };
    expect(idOf(follow(reading, "v", [a, b, c]))).toBe("b");
    expect(idOf(follow(reading, "v", [late, a, c]))).toBe("c");
    expect(idOf(follow(reading, "v", [late, a]))).toBe("a");
    expect(idOf(follow(reading, "v", [late]))).toBe("late");
    expect(follow(reading, "v", [])).toBeUndefined();
  });

  it("keeps one that somebody else decided about", () => {
    const reading = read("v", b, [a, b, c]);
    expect(follow(reading, "v", [a, c])).toBe(reading);
    expect(placeOf(reading, [late, a, c])).toBe(2);
    expect(placeOf(reading, [late, a])).toBe(2);
  });

  it("begins anew in another view", () => {
    expect(idOf(follow(read("v", b, [a, b]), "w", [c]))).toBe("c");
    expect(follow(read("v", b, [a, b]), "w", [])).toBeUndefined();
  });
});

describe("useSettled", () => {
  afterEach(() => void vi.useRealTimers());

  it("is false for half a second after something else came", () => {
    vi.useFakeTimers();
    const { result, rerender } = renderHook(({ id }) => useSettled(id), {
      initialProps: { id: "a" },
    });
    const pass = (time: number) => act(() => vi.advanceTimersByTime(time));
    expect(result.current).toBe(false);
    pass(500);
    expect(result.current).toBe(true);
    rerender({ id: "b" });
    expect(result.current).toBe(false);
    pass(499);
    expect(result.current).toBe(false);
    pass(1);
    expect(result.current).toBe(true);
  });
});

describe("the box", () => {
  async function open(first: GitBoxIssue[]) {
    let waiting = first;
    const box = (): GitBox => ({ issues: waiting, total: waiting.length, more: 0, later: [] });
    const accept = vi.fn((_: { body: unknown }): unknown => problem(409, "stale"));
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount(),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /projects/project-1": makeProjectDetail(),
      "GET /projects/project-1/github-issues": box,
      "POST /github-issues/a/accept": accept,
    });
    const { queryClient } = renderApp("/w/acme/p/WEB/from-github");
    await screen.findByRole("heading", { name: "Title of a" });
    /**
     * The list as it is loaded after a message of the live connection. The cache tells the screen a
     * task later than it ends the request, so wait for what the new list shows before you go on.
     */
    const load = async (next: GitBoxIssue[]) => {
      waiting = next;
      await act(() => queryClient.invalidateQueries({ queryKey: keys.githubBox("project-1") }));
    };
    const user = userEvent.setup();
    const press = (name: string) => user.click(screen.getByRole("button", { name }));
    return { load, press, accept };
  }

  it("keeps the issue that is read and accepts that one", async () => {
    const { load, press, accept } = await open([a, b]);
    await load([late, a, b]);
    expect(await screen.findByText("2 of 3")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Title of a" })).toBeInTheDocument();
    await press("Accept");
    expect(accept.mock.calls[0]?.[0].body).toEqual({ revision: 1 });
  });

  it("asks before it shows a newer text, and leaves out a comment that nobody saw", async () => {
    const { load, press, accept } = await open([issue("a", { comments: [comment("one")] })]);
    const newer = [comment("one"), comment("two")];
    await load([issue("a", { title: "Another title", revision: 2, comments: newer })]);
    expect(await screen.findByRole("button", { name: "Show" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Title of a" })).toBeInTheDocument();
    expect(screen.queryByText("Words of two")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Accept" })).toBeDisabled();

    await press("Show");
    expect(screen.getByRole("heading", { name: "Another title" })).toHaveFocus();
    expect(screen.getByText("With 1 of 2 comments")).toBeInTheDocument();
    await press("Accept");
    expect(accept.mock.calls[0]?.[0].body).toEqual({
      revision: 2,
      comments: [{ id: "one", revision: 1 }],
    });
  });

  it("says when somebody else was faster, and goes on when asked to", async () => {
    const { load, press } = await open([a, b]);
    await load([b]);
    expect(await screen.findByText(/^It is not in this list any more/)).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Title of a" })).toBeInTheDocument();
    for (const name of ["Accept", "Decline", "Duplicate of"]) {
      expect(screen.getByRole("button", { name })).toBeDisabled();
    }
    await press("Go on");
    expect(screen.getByRole("heading", { name: "Title of b" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Accept" })).toBeEnabled();
  });
});
