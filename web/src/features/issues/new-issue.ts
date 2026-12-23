import { useEffect } from "react";
import type { Issue, Priority } from "@/api/types";
import { persisted } from "@/lib/persisted";

/** The project of the issue that was created last. */
export const lastProject = persisted("new-issue-project", "");

export interface NewIssueOptions {
  /** Without it the person picks a project. */
  projectId?: string;
  typeId?: string;
  title?: string;
  description?: string;
  /** Links the issue to the page it was made from. */
  pageId?: string;
  statusId?: string;
  /** The epic or issue above the new one. */
  parentId?: string;
  sprintId?: string;
  assigneeId?: string;
  /** YYYY-MM-DD, such as the day of the calendar that was clicked. */
  startDate?: string;
  dueDate?: string;
  priority?: Priority;
  labelIds?: string[];
  templateId?: string;
  /** Filled from an address. A draft that waits stays apart from it, also without a title or text. */
  fromLink?: boolean;
  /** What of that address was left out or cut, as sentences. */
  notes?: string[];
}

export interface NewIssueRequest {
  options: NewIssueOptions;
  resolve: (issue: Issue | null) => void;
}

type Opener = (request: NewIssueRequest) => void;

const cancel: Opener = ({ resolve }) => resolve(null);
let opener = cancel;

let defaults: NewIssueOptions | null = null;

/**
 * What new issues start with on the current screen, for example the active sprint on its board.
 * Used when the dialog is opened for the same project and with nothing but a title, as the key C
 * and the command menu do.
 */
export function useNewIssueDefaults(next: NewIssueOptions | null) {
  useEffect(() => {
    defaults = next;
    return () => {
      if (defaults === next) defaults = null;
    };
  }, [next]);
}

/** Opens the "new issue" dialog. Resolves with the issue, or null when it was cancelled. */
export function openNewIssue(options: NewIssueOptions = {}): Promise<Issue | null> {
  const { projectId, title, ...rest } = options;
  const plain = Object.values(rest).every((value) => value === undefined);
  const start = plain && defaults?.projectId === projectId ? { ...defaults, title } : options;
  return new Promise((resolve) => opener({ options: start, resolve }));
}

/** The panel host answers openNewIssue for as long as it is on screen. */
export function serveNewIssue(next: Opener): () => void {
  opener = next;
  return () => {
    if (opener === next) opener = cancel;
  };
}
