import { lazyRouteComponent } from "@tanstack/react-router";

// Not part of the shell, so they are loaded when they are about to be needed. The router's way of
// loading gets the page again when an update has taken the file away.
export const IssuePanel = lazyRouteComponent(() => import("./detail/issue-panel"));
export const NewIssueDialog = lazyRouteComponent(() => import("./new-issue-dialog"));

/** Asks for the code of the panel and its editor. Without effect once it is there. */
export async function loadIssuePanel() {
  try {
    await IssuePanel.preload?.();
    const { loadEditor } = await import("@/components/editor");
    await loadEditor();
  } catch {
    // An update has taken the file away. The panel itself gets the page again when it opens.
  }
}
export const loadNewIssue = async () => NewIssueDialog.preload?.();
