import { queryOptions, useQuery } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { Reminder, ReminderInput } from "./types";
import { useAction } from "./use-action";

/** What somebody can be reminded of. */
export interface Reminded {
  kind: "issue" | "page";
  id: string;
}

const pathOf = ({ kind, id }: Reminded) => `/${kind}s/${id}/reminder`;

/** The own ones that are still to come, the next one first. */
export function remindersQuery() {
  return queryOptions({
    queryKey: keys.reminders,
    queryFn: ({ signal }) => api.get<Reminder[]>("/me/reminders", undefined, signal),
  });
}

export function useReminders() {
  return useQuery(remindersQuery());
}

/** Takes the place of the one that is there for the same issue or page. The dialog shows the error. */
export function useSetReminder(about: Reminded) {
  return useAction(
    (input: ReminderInput) => api.put<Reminder>(pathOf(about), input),
    [keys.reminders],
  );
}

export function useDropReminder(about: Reminded) {
  return useAction(() => api.delete(pathOf(about)), [keys.reminders]);
}
