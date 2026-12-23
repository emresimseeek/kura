import { useEffect, useState } from "react";
import type { GitBoxIssue, GitComment } from "@/api/types";

// The box is loaded again by itself, and a new issue comes in on top of the list. What somebody
// reads there stays under their eyes and under the buttons until they go on.

export interface Reading {
  /** One view of the box of one project. */
  view: string;
  /** As it was in the list last. */
  issue: GitBoxIssue;
  /** The order of the list at that time. */
  ids: readonly string[];
  /** The reader is done with it, so the next one follows as soon as it is out of the list. */
  done?: boolean;
}

/** Where the issue stands. When it is gone, where the one after it stands. */
export function placeOf({ issue, ids }: Reading, issues: readonly GitBoxIssue[]): number {
  const now = new Map(issues.map(({ id }, index) => [id, index]));
  const before = ids.indexOf(issue.id);
  for (const id of ids.slice(before)) {
    const place = now.get(id);
    if (place !== undefined) return place;
  }
  for (const id of ids.slice(0, before).reverse()) {
    const place = now.get(id);
    if (place !== undefined) return place + 1;
  }
  return 0;
}

export const read = (
  view: string,
  issue: GitBoxIssue,
  issues: readonly GitBoxIssue[],
): Reading => ({
  view,
  issue,
  ids: issues.map(({ id }) => id),
});

/** What is read now that the list is this one. The same object when nothing changed. */
export function follow(
  reading: Reading | undefined,
  view: string,
  issues: readonly GitBoxIssue[],
): Reading | undefined {
  const [first] = issues;
  if (reading?.view !== view) return first && read(view, first, issues);
  const there = issues.find(({ id }) => id === reading.issue.id);
  if (there) {
    const { ids } = reading;
    const same = ids.length === issues.length && issues.every(({ id }, index) => id === ids[index]);
    return same && there === reading.issue ? reading : { ...reading, ...read(view, there, issues) };
  }
  if (!reading.done) return reading;
  const place = placeOf(reading, issues);
  const next = issues[place] ?? issues[place - 1];
  return next && read(view, next, issues);
}

/** Whether both have the same texts. Everything else may change under the eyes of the reader. */
export const sameTexts = (a: GitBoxIssue, b: GitBoxIssue) =>
  a.revision === b.revision &&
  a.comments.length === b.comments.length &&
  a.comments.every((comment, index) => sameComment(comment, b.comments[index]));

export const sameComment = (a: GitComment, b: GitComment | undefined) =>
  a.id === b?.id && a.revision === b.revision && a.place === b.place;

/**
 * What somebody reads, which stays as it is until they ask for the newer one. same tells whether the
 * texts are the same.
 */
export function useSeen<T>(live: T, same: (a: T, b: T) => boolean) {
  const [seen, setSeen] = useState(live);
  const newer = !same(seen, live);
  return { seen: newer ? seen : live, newer, show: () => setSeen(live) };
}

/** Longer than the second click of a double click takes, shorter than anybody can read. */
const pause = 500;

/**
 * False for a moment after something else came to stand under the pointer. A click in that time was
 * meant for what stood there before.
 */
export function useSettled(shown: string): boolean {
  const [settled, setSettled] = useState<string>();
  useEffect(() => {
    const timer = setTimeout(() => setSettled(shown), pause);
    return () => clearTimeout(timer);
  }, [shown]);
  return settled === shown;
}
