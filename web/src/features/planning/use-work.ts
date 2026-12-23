import { useMemo } from "react";
import { useAccount } from "@/api/account";
import type { Issue, ProjectDetail } from "@/api/types";
import { useMinute } from "@/components/relative-time";
import { useToday } from "@/hooks/use-today";
import { dayReader } from "@/lib/format";
import { type Work, workOf } from "./work";

/**
 * Sorts the issues of a project into what waits, runs, is late, planned or finished. It is the same
 * list until an issue or the day changes, and at midnight it changes by itself.
 */
export function useWork(project: ProjectDetail, issues: Issue[]): Work[] {
  useMinute();
  const today = useToday();
  const { time_zone: timeZone } = useAccount();
  const { statuses } = project;
  return useMemo(() => {
    const categories = new Map(statuses.map(({ id, category }) => [id, category]));
    const context = {
      today,
      dayOf: dayReader(timeZone),
      category: (issue: Issue) => categories.get(issue.status_id),
    };
    return issues.map((issue) => workOf(issue, context));
  }, [issues, statuses, today, timeZone]);
}
