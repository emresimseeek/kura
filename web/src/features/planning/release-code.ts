import type { CodeChange, CodeIssue, Release, ReleaseCode } from "@/api/types";

/** The code of a release, sorted by where the screen shows it. */
export interface CodeParts {
  /** Behind the issues of the release, by the ID of the issue. What is still open comes first. */
  byIssue: ReadonlyMap<string, CodeChange[]>;
  /** Without an issue. */
  loose: CodeChange[];
  /** The same from bots, which mostly update dependencies. */
  updates: CodeChange[];
  /** Issues whose code is in it although they are not. */
  elsewhere: { issue: CodeIssue; changes: CodeChange[] }[];
  /** Only with issues that this person cannot read. */
  hidden: CodeChange[];
}

/**
 * Every change of the list is in one of the parts, so nothing that was merged is out of sight.
 * leftOut says that the screen has a list of its own for finished issues that are in no release.
 */
export function codeParts(
  code: Pick<ReleaseCode, "changes" | "related">,
  releaseId: string | null,
  leftOut: boolean,
): CodeParts {
  const byIssue = new Map<string, CodeChange[]>();
  const others = new Map<string, CodeParts["elsewhere"][number]>();
  const parts: CodeParts = { byIssue, loose: [], updates: [], elsewhere: [], hidden: [] };
  const behind = (id: string, change: CodeChange) => {
    const known = byIssue.get(id);
    if (known) known.push(change);
    else byIssue.set(id, [change]);
  };
  const open = (change: CodeChange) => change.state === "open" || change.state === "draft";
  const related = code.related.filter((change) => change.state !== "closed");
  for (const change of related.filter(open)) {
    for (const issue of change.issues) behind(issue.id, change);
  }
  for (const change of code.changes) {
    if (change.issues.length === 0) {
      if (change.hidden_issues > 0) parts.hidden.push(change);
      else (change.bot ? parts.updates : parts.loose).push(change);
    }
    for (const issue of change.issues) {
      behind(issue.id, change);
      if (releaseId !== null && issue.release_ids.includes(releaseId)) continue;
      if (leftOut && issue.resolved_at !== null && issue.release_ids.length === 0) continue;
      const known = others.get(issue.id);
      if (known) known.changes.push(change);
      else others.set(issue.id, { issue, changes: [change] });
    }
  }
  for (const change of related.filter((change) => !open(change))) {
    for (const issue of change.issues) behind(issue.id, change);
  }
  parts.elsewhere = [...others.values()];
  return parts;
}

/**
 * The title at GitHub, as far as it says more than the name and the tag: "Faster search" of
 * "v1.4.0: Faster search", and "" when nothing is left.
 */
export function ownTitle(release: Pick<Release, "name" | "git">): string {
  let title = release.git?.title.trim() ?? "";
  for (const name of [release.name, release.git?.tag ?? ""]) {
    const plain = name.replace(/^v(?=\d)/i, "");
    for (const start of [name, plain]) {
      if (!start || !title.toLowerCase().startsWith(start.toLowerCase())) continue;
      const rest = title.slice(start.length);
      // "1.4" is no start of "1.4.1".
      if (rest && !/^[\s:\-–—|,(]/.test(rest)) continue;
      title = rest.replace(/^[\s:\-–—|,]+/, "");
      break;
    }
  }
  return title;
}

/** What GitHub has of a release, where that is worth a word. */
export type GitPlace = "there" | "draft" | "gone" | "missing";

/**
 * A release that came out before the project was connected is only missing at GitHub when the past
 * was taken over. Before that nobody has looked.
 */
export function gitPlace(
  release: Pick<Release, "git" | "state" | "released_at">,
  repo: { connected_at: number; past: string; read_at: number | null } | null | undefined,
): GitPlace | null {
  if (release.git) {
    if (release.git.gone) return "gone";
    return release.git.draft ? "draft" : "there";
  }
  if (!repo || repo.read_at === null || release.state !== "released") return null;
  const seen = (release.released_at ?? 0) >= repo.connected_at || repo.past === "done";
  return seen ? "missing" : null;
}
