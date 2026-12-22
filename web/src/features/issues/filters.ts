import { useQueryClient } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { useEffect, useEffectEvent } from "react";
import { useAccount } from "@/api/account";
import { pinnedFiltersQuery } from "@/api/issues";
import { useOptionalProject, useWorkspace } from "@/features/shell";
import {
  type FilterName,
  filterPlace,
  filtersIn,
  filterText,
  type IssueFilters,
  pinnedFilters,
  readFilters,
  remember,
  remembered,
  sameFilters,
  withoutOf,
} from "./filter-values";

export * from "./filter-values";

/**
 * The filters of the current screen. They live in the address, so a link shows the same issues.
 * Every view of a project starts with those used there last, unless the address has some.
 * unwanted names filters that make no sense on this screen. They are kept for the others, and so is
 * the one for standards while they are off. view keeps the filters of a screen of the workspace apart
 * from those of the others.
 */
export function useIssueFilters(
  unwanted: readonly FilterName[] = [],
  view?: "all",
): {
  filters: IssueFilters;
  setFilters: (next: IssueFilters) => void;
} {
  const { filters: address } = useSearch({ strict: false });
  const workspace = useWorkspace();
  const project = useOptionalProject();
  const without = withoutOf(project, unwanted);
  const place = filterPlace(useAccount().id, (project ?? workspace).id, view);
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const last = remembered.use()[place];
  // Used before the address has them too, so the screen never shows everything for a moment.
  const text = address ?? last;

  const show = (next: string | undefined) => {
    void navigate({
      to: ".",
      search: (previous) => ({ ...previous, filters: next }),
      replace: true,
    });
  };
  /** A pinned filter is a place of its own, so it does not stay when the person goes elsewhere. */
  const isPinned = (given: string) =>
    queryClient
      .getQueryData(pinnedFiltersQuery(workspace.id).queryKey)
      ?.some((pin) => sameFilters(pinnedFilters(pin), filtersIn(given, []))) ?? false;
  const arrive = useEffectEvent((given: string | undefined, at: string) => {
    if (given) return isPinned(given) ? undefined : remember(at, given);
    if (remembered.get()[at]) show(remembered.get()[at]);
  });
  useEffect(() => arrive(address, place), [address, place]);

  const all = filtersIn(text, []);
  const kept = Object.fromEntries(without.map((name) => [name, all[name]]));
  return {
    filters: filtersIn(text, without),
    setFilters: (next) => {
      const changed = filterText(readFilters({ ...kept, ...next }));
      remember(place, changed);
      show(changed);
    },
  };
}
