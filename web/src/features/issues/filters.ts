import { useNavigate, useSearch } from "@tanstack/react-router";
import { useEffect, useEffectEvent } from "react";
import { useAccount } from "@/api/account";
import { useOptionalProject, useWorkspace } from "@/features/shell";
import {
  type FilterName,
  filterPlace,
  filtersIn,
  filterText,
  type IssueFilters,
  readFilters,
  remember,
  remembered,
} from "./filter-values";

export * from "./filter-values";

/**
 * The filters of the current screen. They live in the address, so a link shows the same issues.
 * Every view of a project starts with those used there last, unless the address has some.
 * unwanted names filters that make no sense on this screen. They are kept for the others, and so is
 * the one for standards while they are off.
 */
export function useIssueFilters(unwanted: readonly FilterName[] = []): {
  filters: IssueFilters;
  setFilters: (next: IssueFilters) => void;
} {
  const { filters: address } = useSearch({ strict: false });
  const workspace = useWorkspace();
  const project = useOptionalProject();
  const without: readonly FilterName[] =
    project?.standards_enabled === false ? [...unwanted, "standard"] : unwanted;
  const place = filterPlace(useAccount().id, (project ?? workspace).id);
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
  const arrive = useEffectEvent((given: string | undefined, at: string) => {
    if (given) remember(at, given);
    else if (remembered.get()[at]) show(remembered.get()[at]);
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
