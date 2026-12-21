import { useEffect, useLayoutEffect, useRef } from "react";
import type { Issue } from "@/api/types";

/** A screen with cards or rows. */
interface IssueItems {
  /** The selected issues, or the one that holds the focus. */
  current: () => Issue[];
  /** What an action on this card or row is for: the whole selection when it is part of it. */
  pick: (id: string) => Issue[];
  /** Keeps the focus on an issue that is about to move, or on the next one when it goes away. */
  follow: (id: string) => void;
}

let items: IssueItems | null = null;
/** Issues with a panel or page of their own. The last one lies on top. */
const opened: (() => Issue)[] = [];

/** Holds what the last render gave. An effect event does not do, because it cannot be read while rendering. */
function useLatest<T>(value: T) {
  const latest = useRef(value);
  useLayoutEffect(() => {
    latest.current = value;
  });
  return latest;
}

/** The cards or rows on screen take part in the keys, the menus and the command menu. */
export function useCurrentItems(next: IssueItems) {
  const latest = useLatest(next);
  useEffect(() => {
    const entry: IssueItems = {
      current: () => latest.current.current(),
      pick: (id) => latest.current.pick(id),
      follow: (id) => latest.current.follow(id),
    };
    items = entry;
    return () => {
      if (items === entry) items = null;
    };
  }, [latest]);
}

/** So does an issue that is open. Its panel or page carries surfaceOf(issue.id). */
export function useCurrentIssue(issue: Issue) {
  const latest = useLatest(issue);
  useEffect(() => {
    const entry = () => latest.current;
    opened.push(entry);
    return () => void opened.splice(opened.indexOf(entry), 1);
  }, [latest]);
}

export const surfaceOf = (issueId: string | undefined) => ({ "data-issue-surface": issueId });

/**
 * The issues that keys and the command menu act on now: the open one while the focus is in it, then
 * the selected ones, then the card or row with the focus, then the open one.
 */
export function currentIssues(): Issue[] {
  const surface = document.activeElement?.closest<HTMLElement>("[data-issue-surface]");
  const open = opened.map((read) => read());
  const focused = surface && open.findLast(({ id }) => id === surface.dataset.issueSurface);
  if (focused) return [focused];
  const listed = items?.current() ?? [];
  return listed.length > 0 ? listed : open.slice(-1);
}

export const pickIssues = (id: string): Issue[] => items?.pick(id) ?? [];

export const followIssue = (id: string) => items?.follow(id);
