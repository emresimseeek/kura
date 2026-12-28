import { markErrorShown } from "@/lib/errors";
import { ApiError, isApiError } from "./client";
import type {
  BulkResult,
  Issue,
  IssueInput,
  PageInput,
  ProjectDetail,
  StandardMissing,
} from "./types";

// Every change that a standard can refuse goes through this file, with "standard_unmet" for what an
// issue or page has to have and with "done_unmet" for what comes before done. The person is asked
// for what is missing, and the change is sent again with it. The dialog is in features/standards,
// and nothing else has to know the codes. Two forms handle them by themselves and offer the backlog
// instead: the one for a new issue, which already has every field, and the one that moves an issue
// to another project, where other standards hold.

/** Whether a standard refused a change. The error says what is missing. */
export const isUnmet = (error: unknown): error is ApiError =>
  isApiError(error, "standard_unmet") || isApiError(error, "done_unmet");

/** A change that was refused. */
export type Refused =
  | {
      kind: "issue";
      id: string;
      /** Values on their way to the server. They count when it is worked out what is missing. */
      change?: IssueInput;
      /** Sends the change again, together with what was filled in. */
      send: (filled: IssueInput) => Promise<unknown>;
    }
  | {
      kind: "page";
      id: string;
      change?: PageInput;
      send: (filled: PageInput) => Promise<unknown>;
    };

export interface Completion {
  refused: Refused;
  missing: StandardMissing[];
  /** The change is saved already, so this can also wait. */
  later?: boolean;
  /** Runs when the person does not fill it in. */
  onCancel?: () => void;
}

type Opener = (completion: Completion) => void;
let opener: Opener | null = null;

/** The dialog answers for as long as it is on screen. */
export function serveCompletions(next: Opener): () => void {
  opener = next;
  return () => {
    if (opener === next) opener = null;
  };
}

/** Opens the dialog. False when the error is another one, or when nothing can show the dialog. */
export function askToComplete(error: unknown, refused: Refused, onCancel?: () => void): boolean {
  if (!opener || !isUnmet(error)) return false;
  markErrorShown(error);
  opener({ refused, missing: error.missing, onCancel });
  return true;
}

type Subject<Input> = { kind: Refused["kind"]; id: string; change?: Input };

/**
 * Whether work on an issue has just begun without a due date, in a project that wants one. was is
 * the status it had before. A subtask happens within the dates of its parent.
 */
export function beganUndated(
  project: Pick<ProjectDetail, "statuses" | "types" | "required_fields">,
  issue: Pick<Issue, "status_id" | "type_id" | "due_date">,
  was: string,
): boolean {
  const working = (id: string) =>
    project.statuses.find((status) => status.id === id)?.category === "in_progress";
  return (
    issue.due_date === null &&
    working(issue.status_id) &&
    !working(was) &&
    project.types.find((type) => type.id === issue.type_id)?.level !== "subtask" &&
    Boolean(project.required_fields[issue.type_id]?.includes("due_date"))
  );
}

/** Asks when an issue is due that somebody has just begun. Leaving it open changes nothing. */
export function askWhenDue(refused: Refused) {
  opener?.({ refused, missing: [{ kind: "field", name: "due_date" }], later: true });
}

let waitingCompletions = 0;
const waitingListeners = new Set<() => void>();

function emitWaitingCompletions() {
  for (const listener of waitingListeners) listener();
}

export function subscribeWaitingCompletions(listener: () => void) {
  waitingListeners.add(listener);
  return () => {
    waitingListeners.delete(listener);
  };
}

export function getWaitingCompletions() {
  return waitingCompletions;
}

/**
 * Sends a change and answers when it is done, also when something had to be filled in first. Fails
 * with the first error when the person gives up.
 */
export async function completed<Input extends IssueInput | PageInput, Answer>(
  subject: Subject<Input> | (() => Promise<Subject<Input>>),
  /** Called without values first, and then with those that were filled in. */
  send: (filled?: Input) => Promise<Answer>,
  options?: { background?: boolean },
): Promise<Answer> {
  try {
    return await send();
  } catch (error) {
    if (!isUnmet(error)) throw error;
    const known = typeof subject === "function" ? await subject() : subject;
    let waiting = false;
    const setWaiting = (next: boolean) => {
      if (options?.background || waiting === next) return;
      waiting = next;
      waitingCompletions += next ? 1 : -1;
      emitWaitingCompletions();
    };
    return new Promise((resolve, reject) => {
      const refused = {
        ...known,
        send: async (filled: Input) => {
          setWaiting(false);
          try {
            resolve(await send(filled));
          } catch (failure) {
            setWaiting(true);
            throw failure;
          }
        },
      } as Refused;
      if (
        !askToComplete(error, refused, () => {
          setWaiting(false);
          reject(error);
        })
      ) {
        reject(error);
        return;
      }
      setWaiting(true);
    });
  }
}

/**
 * Asks for the refused issues of a bulk change and takes them out of the failures. unchanged has
 * all that the change did not reach, for either reason.
 */
export function completeBulk(
  result: BulkResult,
  refused: (issueId: string) => Refused | null,
): BulkResult & { unchanged: string[] } {
  const failed = result.failed.filter((item) => {
    const error = new ApiError(422, item.code, item.detail, item.missing);
    if (!isUnmet(error)) return true;
    const known = refused(item.id);
    return !known || !askToComplete(error, known);
  });
  return { ...result, failed, unchanged: result.failed.map((item) => item.id) };
}

/** What was filled in wins over the change it completes. Fields that were left alone are undefined. */
export function mergeIssueInput(change: IssueInput, filled: IssueInput = {}): IssueInput {
  const given = Object.entries(filled).filter(([, value]) => value !== undefined);
  const next: IssueInput = { ...change, ...Object.fromEntries(given) };
  if (change.fields && filled.fields) next.fields = { ...change.fields, ...filled.fields };
  if (filled.label_ids) {
    // The whole set cannot be sent together with single changes to it.
    delete next.add_label_ids;
    delete next.remove_label_ids;
  }
  return next;
}
