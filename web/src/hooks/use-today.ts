import { useAccount } from "@/api/account";
import { today } from "@/lib/format";

/** Today as YYYY-MM-DD in the person's time zone. An open issue due before this is overdue. */
export function useToday(): string {
  return today(useAccount().time_zone);
}
