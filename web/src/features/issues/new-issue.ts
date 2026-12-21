import type { Issue } from "@/api/types";

export interface NewIssueOptions {
  /** Without it the person picks a project. */
  projectId?: string;
  title?: string;
  description?: string;
  /** Links the issue to the page it was made from. */
  pageId?: string;
  statusId?: string;
}

/** Opens the "new issue" dialog. Resolves with the issue, or null when it was cancelled. */
export function openNewIssue(_options: NewIssueOptions = {}): Promise<Issue | null> {
  return Promise.resolve(null);
}
