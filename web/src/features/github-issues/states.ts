import type { IssueGitHub } from "@/api/types";

/** What stands in one line behind the address of an issue at GitHub, or null when all is as usual. */
export type LineState =
  | "deleted"
  | "moved"
  | "hidden"
  | "unfollowed"
  | "stillOpen"
  | "openAgain"
  | "closed"
  | null;

/**
 * done says whether the issue is finished here. What became of the issue at GitHub comes first, and
 * where nothing is followed any more its state is an old one, which nobody should trust.
 */
export function lineState(github: IssueGitHub, done: boolean): LineState {
  if (github.gone) return github.gone;
  if (!github.follows) return "unfollowed";
  if (done && github.state === "open") {
    return github.state_reason === "reopened" ? "openAgain" : "stillOpen";
  }
  // Why it was not finished has a sentence of its own.
  if (!done && github.state === "closed" && !github.refused) return "closed";
  return null;
}

/** Why an issue that was closed at GitHub is still open here. */
export function refusal(github: IssueGitHub, done: boolean): string | null {
  return !done && github.state === "closed" ? github.refused : null;
}
