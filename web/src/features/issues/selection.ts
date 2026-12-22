import { useSearch } from "@tanstack/react-router";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useUpdateIssue } from "@/api/issues";
import type { Issue } from "@/api/types";
import { useShortcut } from "@/hooks/use-shortcut";
import { showFocusRing } from "@/lib/focus-ring";
import { useCurrentItems } from "./actions/current";
import type { Lookup } from "./lookup";
import { openIssue } from "./open-issue";
import type { ShownFields } from "./shown-fields";

export interface Selection {
  /** The selected issues that are still on screen, in screen order. */
  issues: Issue[];
  has: (id: string) => boolean;
  /** With range, everything between the last chosen issue and this one follows it. */
  toggle: (id: string, range?: boolean) => void;
  clear: () => void;
}

/** order holds every issue of the screen from top to bottom, also those that are not rendered. */
export function useSelection(order: Issue[]): Selection {
  const [ids, setIds] = useState<ReadonlySet<string>>(new Set());
  const anchor = useRef<string>(undefined);
  const latest = useRef(order);
  useLayoutEffect(() => {
    latest.current = order;
  }, [order]);

  // The same function for as long as the screen is open, so that rows do not render again.
  const toggle = useCallback((id: string, range = false) => {
    const all = latest.current.map((issue) => issue.id);
    const to = all.indexOf(id);
    const from = range && anchor.current ? all.indexOf(anchor.current) : -1;
    anchor.current = id;
    const touched = from < 0 ? [id] : all.slice(Math.min(from, to), Math.max(from, to) + 1);
    setIds((previous) => {
      const next = new Set(previous);
      for (const item of touched) {
        if (previous.has(id)) next.delete(item);
        else next.add(item);
      }
      return next;
    });
  }, []);

  return useMemo(
    () => ({
      issues: ids.size > 0 ? order.filter((issue) => ids.has(issue.id)) : [],
      has: (id) => ids.has(id),
      toggle,
      clear: () => setIds(new Set()),
    }),
    [ids, order, toggle],
  );
}

/** The issue whose card or row holds the focus. Its box has data-issue-item, its link data-issue. */
export function focusedIssue(): string | undefined {
  const holder = document.activeElement?.closest("[data-issue-item]");
  return holder?.querySelector<HTMLElement>("[data-issue]")?.dataset.issue;
}

export function focusIssue(id: string, options?: FocusOptions): boolean {
  const link = document.querySelector<HTMLElement>(`[data-issue="${CSS.escape(id)}"]`);
  link?.focus(options);
  return link !== null;
}

/** How long an issue that was changed may take to reach its new place, in milliseconds. */
const settleTime = 3000;

/**
 * Keeps the focus on an issue that moves to another column or group, where it is rendered anew, and
 * gives it to the next one when the issue leaves the screen.
 */
function useFollow(order: Issue[], focus: (id: string) => void) {
  const followed = useRef<{ id: string; index: number; until: number }>(undefined);
  useEffect(() => {
    const target = followed.current;
    if (!target || performance.now() > target.until) return;
    const index = order.findIndex(({ id }) => id === target.id);
    const moved = index >= 0 && index !== target.index;
    if (moved) target.index = index;
    if (document.activeElement === document.body) {
      const issue = order[target.index] ?? order.at(-1);
      if (issue) focus(issue.id);
    } else if (moved && focusedIssue() === target.id) {
      // It kept the focus, but may have left the visible part.
      document.activeElement?.closest("[data-issue-item]")?.scrollIntoView({ block: "nearest" });
    }
    // Otherwise someone went on to something else meanwhile.
  }, [order, focus]);

  return (id: string) => {
    const index = order.findIndex((issue) => issue.id === id);
    if (index >= 0) followed.current = { id, index, until: performance.now() + settleTime };
  };
}

/**
 * J and K go from issue to issue, and open the next one where one is open beside them. The answer
 * is follow, see useFollow. reveal scrolls an issue into the rendered range.
 */
function useSteps(order: Issue[], reveal?: (id: string) => void) {
  const { issue: openRef } = useSearch({ strict: false });
  const cursor = useRef<string>(undefined);
  /** The issue that gets the focus once it is rendered. */
  const awaited = useRef<string>(undefined);
  const latestReveal = useRef(reveal);
  useLayoutEffect(() => {
    latestReveal.current = reveal;
  });

  const focus = useCallback((id: string) => {
    awaited.current = undefined;
    if (focusIssue(id)) return;
    awaited.current = id;
    latestReveal.current?.(id);
    // The item is rendered in the frame after the scroll.
    requestAnimationFrame(() =>
      requestAnimationFrame(() => {
        // Not when a key went on to another one meanwhile.
        if (awaited.current !== id) return;
        awaited.current = undefined;
        focusIssue(id);
      }),
    );
  }, []);
  const follow = useFollow(order, focus);

  const move = (step: number) => {
    const current = awaited.current ?? focusedIssue() ?? (openRef ? undefined : cursor.current);
    const from = order.findIndex((issue) =>
      current ? issue.id === current : issue.key === openRef || issue.id === openRef,
    );
    const next = order[from < 0 ? 0 : Math.min(order.length - 1, Math.max(0, from + step))];
    if (!next) return;
    cursor.current = next.id;
    showFocusRing();
    focus(next.id);
    if (openRef) openIssue(next.key);
  };
  useShortcut("next", () => move(1));
  useShortcut("previous", () => move(-1));
  return follow;
}

/** J and K, and the keys for the issue with the focus, on a screen without a selection. */
export function useIssueKeys(order: Issue[]): (id: string) => void {
  const follow = useSteps(order);
  const one = (id: string | undefined) => order.filter((issue) => issue.id === id);
  useCurrentItems({ current: () => one(focusedIssue()), pick: one, follow });
  return follow;
}

/**
 * What the board, the lists and the backlog share: selection, editing titles, changes and keys.
 * J and K move, X selects, E edits the title and Esc clears the selection. Enter follows the link.
 * reveal scrolls an issue into the rendered range.
 */
export function useIssueItems(
  order: Issue[],
  lookup: Lookup,
  shown: ShownFields,
  reveal: (id: string) => void,
) {
  const update = useUpdateIssue();
  const selection = useSelection(order);
  const [editing, setEditing] = useState<string | null>(null);
  const onEditDone = useCallback(() => setEditing(null), []);
  const { issue: openRef } = useSearch({ strict: false });
  const follow = useSteps(order, reveal);

  useCurrentItems({
    current: () => {
      if (selection.issues.length > 0) return selection.issues;
      const id = focusedIssue();
      return order.filter((issue) => issue.id === id);
    },
    pick: (id) => (selection.has(id) ? selection.issues : order.filter((item) => item.id === id)),
    follow,
  });

  useShortcut("select", () => {
    const id = focusedIssue();
    if (id) selection.toggle(id);
  });
  // While an issue is open beside the list, E and Esc belong to that issue.
  useShortcut(
    "editTitle",
    () => {
      const issue = order.find((item) => item.id === focusedIssue());
      if (issue && lookup.canWrite(issue)) setEditing(issue.id);
    },
    { enabled: !openRef },
  );
  useShortcut("close", selection.clear, { enabled: !openRef && selection.issues.length > 0 });

  /** The props of a card or row. */
  const itemProps = (issue: Issue) => ({
    issue,
    lookup,
    shown,
    selected: selection.has(issue.id),
    open: openRef === issue.key || openRef === issue.id,
    editing: editing === issue.id,
    onEditDone,
    onSelect: selection.toggle,
    onUpdate: update.mutate,
  });

  return { selection, itemProps };
}
