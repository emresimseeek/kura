import { lazyPart } from "@/lib/lazy-part";

// Not part of the shell, so they are loaded when they are about to be needed.
export const IssuePanel = lazyPart(() => import("./detail/issue-panel"));
export const NewIssueDialog = lazyPart(() => import("./new-issue-dialog"));

/** Asks for the code of the panel and its editor. Without effect once it is there. */
export async function loadIssuePanel() {
  try {
    await IssuePanel.preload?.();
    const { loadEditor } = await import("@/components/editor");
    await loadEditor();
  } catch {
    // It could not be had. The panel itself says why when it opens.
  }
}
export const loadNewIssue = async () => NewIssueDialog.preload?.();
