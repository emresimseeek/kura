import type { Issue } from "@/api/types";
import type { IssueActionId } from "./list";

/** A place in the window. A point has no width and height. */
export interface Place {
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface ActionRequest {
  action: IssueActionId;
  issues: Issue[];
  /** Where a list to choose from opens. Left out, it opens at the issue. */
  at?: Place;
}

/** Where an element is now. */
export function placeOf(element: Element): Place {
  const { x, y, width, height } = element.getBoundingClientRect();
  return { x, y, width, height };
}

export interface MenuRequest {
  issues: Issue[];
  at: Place;
}

interface Server {
  run: (request: ActionRequest) => void;
  openMenu: (request: MenuRequest) => void;
}

let server: Server | null = null;

/** Runs an action of the shared list. The focus must already be where it belongs afterwards. */
export function runIssueAction(request: ActionRequest) {
  server?.run(request);
}

/** Opens the menu with every action for these issues. */
export function openIssueMenu(request: MenuRequest) {
  server?.openMenu(request);
}

/** The action host answers for as long as it is on screen. */
export function serveIssueActions(next: Server): () => void {
  server = next;
  return () => {
    if (server === next) server = null;
  };
}
