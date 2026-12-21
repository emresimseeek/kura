import { useQuery } from "@tanstack/react-query";
import { accountQuery } from "@/api/account";
import type { WeekStart } from "@/api/types";

const days = { sunday: 0, monday: 1, saturday: 6 } as const satisfies Record<WeekStart, number>;

/** The first day of the week from the preferences, as Date.getDay() counts. */
export function useWeekStart(): 0 | 1 | 6 {
  // Not the suspending useAccount, so that date pickers also work before the account is loaded.
  return days[useQuery(accountQuery).data?.week_start ?? "monday"];
}
