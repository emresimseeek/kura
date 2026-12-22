import { useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { loadIssue, loadIssueText } from "./issue-data";
import { loadIssuePanel } from "./lazy";

/** Long enough that a pointer on its way over the cards loads nothing. */
const restTime = 60;

/**
 * Loads an issue before its link is clicked: the issue itself when the pointer rests on it or it
 * gets the focus, the rest as soon as the button goes down. One listener serves all cards and rows.
 */
export function useIssueAhead(workspaceId: string) {
  const client = useQueryClient();
  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    let resting: string | undefined;
    const keyAt = ({ target }: Event) =>
      target instanceof Element
        ? target.closest<HTMLElement>("[data-issue-key]")?.dataset.issueKey
        : undefined;

    const rest = (event: Event) => {
      const key = keyAt(event);
      if (key === resting) return;
      resting = key;
      clearTimeout(timer);
      if (!key) return;
      timer = setTimeout(() => {
        void loadIssuePanel();
        void loadIssueText(client, workspaceId, key);
      }, restTime);
    };
    // Cards that pass below a still pointer are not what it is for.
    const move = () => {
      clearTimeout(timer);
      resting = undefined;
    };
    const press = (event: Event) => {
      const key = keyAt(event);
      if (!key) return;
      void loadIssuePanel();
      loadIssue(client, workspaceId, key).catch(() => {});
    };
    document.addEventListener("pointerover", rest, { passive: true });
    document.addEventListener("focusin", rest);
    document.addEventListener("scroll", move, { capture: true, passive: true });
    document.addEventListener("pointerdown", press, { passive: true });
    return () => {
      clearTimeout(timer);
      document.removeEventListener("pointerover", rest);
      document.removeEventListener("focusin", rest);
      document.removeEventListener("scroll", move, { capture: true });
      document.removeEventListener("pointerdown", press);
    };
  }, [client, workspaceId]);
}
