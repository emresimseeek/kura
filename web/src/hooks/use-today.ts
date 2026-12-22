import { useQuery } from "@tanstack/react-query";
import { accountQuery, useAccount } from "@/api/account";
import { today } from "@/lib/format";

/** Today as YYYY-MM-DD in the person's time zone. An open issue due before this is overdue. */
export function useToday(): string {
  return today(useAccount().time_zone);
}

/** The same for a skeleton, which cannot wait for the account. Until then the browser says it. */
export function useProbablyToday(): string {
  const { timeZone } = Intl.DateTimeFormat().resolvedOptions();
  return today(useQuery(accountQuery).data?.time_zone || timeZone);
}
