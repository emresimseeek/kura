import { markErrorShown } from "@/lib/errors";
import { ApiError, isApiError } from "./client";
import type { BulkResult, IssueInput, PageInput, StandardMissing } from "./types";

// Every change that a standard can refuse with "standard_unmet" goes through this file. The person
// is asked for what is missing, and the change is sent again with it. The dialog is in
// features/standards, and nothing else has to know the code. Two forms
// handle it by themselves and offer the backlog instead: the one for a new issue, which already has
// every field, and the one that moves an issue to another project, where other standards hold.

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
  if (!opener || !isApiError(error, "standard_unmet")) return false;
  markErrorShown(error);
  opener({ refused, missing: error.missing, onCancel });
  return true;
}

type Subject<Input> = { kind: Refused["kind"]; id: string; change?: Input };

/**
 * Sends a change and answers when it is done, also when something had to be filled in first. Fails
 * with the first error when the person gives up.
 */
export async function completed<Input extends IssueInput | PageInput, Answer>(
  subject: Subject<Input> | (() => Promise<Subject<Input>>),
  /** Called without values first, and then with those that were filled in. */
  send: (filled?: Input) => Promise<Answer>,
): Promise<Answer> {
  try {
    return await send();
  } catch (error) {
    if (!isApiError(error, "standard_unmet")) throw error;
    const known = typeof subject === "function" ? await subject() : subject;
    return new Promise((resolve, reject) => {
      const refused = {
        ...known,
        send: async (filled: Input) => resolve(await send(filled)),
      } as Refused;
      if (!askToComplete(error, refused, () => reject(error))) reject(error);
    });
  }
}

/** Asks for the refused issues of a bulk change and takes them out of the failures. */
export function completeBulk(
  result: BulkResult,
  refused: (issueId: string) => Refused | null,
): BulkResult {
  const failed = result.failed.filter((item) => {
    if (item.code !== "standard_unmet") return true;
    const known = refused(item.id);
    const error = new ApiError(422, item.code, item.detail, item.missing);
    return !known || !askToComplete(error, known);
  });
  return { ...result, failed };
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
