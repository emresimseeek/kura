import { describe, expect, it } from "vitest";
import type { IssueGitHub } from "@/api/types";
import { lineState, refusal } from "./states";

const github = (values: Partial<IssueGitHub> = {}): IssueGitHub => ({
  repo: "nova-works/rocket",
  number: 12,
  url: "https://github.com/nova-works/rocket/issues/12",
  author: "mira",
  follows: true,
  state: "open",
  state_reason: "",
  closed_at: null,
  title_from: "github",
  text_from: "github",
  differs: false,
  refused: null,
  gone: null,
  gone_at: null,
  waiting: 0,
  ...values,
});

describe("lineState", () => {
  it("says nothing while both sides agree", () => {
    expect(lineState(github(), false)).toBeNull();
    expect(lineState(github({ state: "closed", state_reason: "completed" }), true)).toBeNull();
  });

  it("tells one that is still open from one that was opened again", () => {
    expect(lineState(github(), true)).toBe("stillOpen");
    expect(lineState(github({ state_reason: "reopened" }), true)).toBe("openAgain");
  });

  it("does not repeat that it is closed where the reason stands", () => {
    const closed = github({ state: "closed" });
    const refused = github({ state: "closed", refused: "No way from Backlog to Done" });
    expect(lineState(closed, false)).toBe("closed");
    expect(lineState(refused, false)).toBeNull();
    expect(refusal(refused, false)).toBe("No way from Backlog to Done");
    // Somebody finished it here since.
    expect(refusal(refused, true)).toBeNull();
  });

  it("does not trust the state of an issue that is gone or not followed", () => {
    expect(lineState(github({ gone: "moved", follows: false }), true)).toBe("moved");
    expect(lineState(github({ follows: false }), true)).toBe("unfollowed");
  });
});
