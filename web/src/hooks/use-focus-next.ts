import { useCallback, useEffect, useRef } from "react";

/** The top of a version. Its first button is one step on. */
export const releaseHead = "[data-release-head]";
/** The first group of issues. */
export const issueGroup = "[data-issue-group]";
export const issueLink = (id: string) => `[data-issue="${CSS.escape(id)}"]`;
export const changeLink = (id: string) => `[data-change="${CSS.escape(id)}"]`;
/** A pull request or commit at its issue, which can stand beside the list of them. */
export const issueChange = (id: string) => `[data-issue-change="${CSS.escape(id)}"]`;
/** Adds a link to an issue: in the section of its links, and where there is none yet. */
export const addUrl = "[data-add-url]";
export const addFirstUrl = "[data-add-first-url]";
export const versionLink = (id: string) => `[data-version="${CSS.escape(id)}"]`;

/**
 * Gives the focus a new place when what has it goes away, so that the keyboard goes on from there
 * and not from the top of the window. The places are tried in their order, after each change of the
 * component, until one is there or the person does something else.
 */
export function useFocusNext(): (...places: string[]) => void {
  const wanted = useRef<string[]>([]);
  const look = useCallback(() => {
    if (wanted.current.length === 0) return;
    const active = document.activeElement;
    if (active && active !== document.body) return;
    for (const place of wanted.current) {
      const element = document.querySelector<HTMLElement>(place);
      if (!element) continue;
      wanted.current = [];
      element.focus({ preventScroll: true });
      return;
    }
  }, []);
  useEffect(look);
  useEffect(() => {
    const forget = () => {
      wanted.current = [];
    };
    document.addEventListener("pointerdown", forget, true);
    document.addEventListener("keydown", forget, true);
    return () => {
      document.removeEventListener("pointerdown", forget, true);
      document.removeEventListener("keydown", forget, true);
    };
  }, []);
  return useCallback(
    (...places) => {
      wanted.current = places;
      look();
    },
    [look],
  );
}
