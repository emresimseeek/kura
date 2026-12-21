import { useState } from "react";
import type { IssueQuery } from "@/api/types";

/** The part of an issue query that people choose. Add project_id and sort to load issues. */
export type IssueFilters = Pick<
  IssueQuery,
  | "q"
  | "status_id"
  | "category"
  | "type_id"
  | "priority"
  | "assignee_id"
  | "label_id"
  | "sprint_id"
  | "parent_id"
  | "release_id"
  | "due_from"
  | "due_to"
>;

/** The filters of the current screen. */
export function useIssueFilters(): {
  filters: IssueFilters;
  setFilters: (next: IssueFilters) => void;
} {
  const [filters, setFilters] = useState<IssueFilters>({});
  return { filters, setFilters };
}
