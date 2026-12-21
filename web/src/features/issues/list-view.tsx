import type { UseQueryResult } from "@tanstack/react-query";
import { type ReactNode, useMemo, useRef } from "react";
import type { IssueList as IssueListData, IssueSort } from "@/api/types";
import { ErrorState } from "@/components/error-state";
import { ListSkeleton } from "@/components/skeletons";
import { t } from "@/i18n";
import { BulkBar } from "./bulk-bar";
import { DisplayChoice } from "./display-menu";
import type { DragAreaHandle } from "./drag";
import type { GroupBy, IssueGroup } from "./groups";
import { IssueList } from "./issue-list";
import type { Lookup } from "./lookup";
import { CutOffNotice } from "./screen";
import { useIssueItems } from "./selection";
import type { ShownFields } from "./shown-fields";

/** The rows of the list and of "My issues", with selection, keys and the bulk bar. */
export function ListView({
  issues,
  groups,
  lookup,
  shown,
  label,
  empty,
}: {
  issues: UseQueryResult<IssueListData>;
  groups: IssueGroup[];
  lookup: Lookup;
  shown: ShownFields;
  label: string;
  empty: ReactNode;
}) {
  const list = useRef<DragAreaHandle>(null);
  const order = useMemo(() => groups.flatMap((group) => group.items), [groups]);
  const { selection, itemProps } = useIssueItems(order, lookup, shown, (id) =>
    list.current?.reveal(id),
  );

  if (issues.isPending) return <ListSkeleton />;
  if (issues.isError && !issues.data) {
    return <ErrorState error={issues.error} onRetry={() => void issues.refetch()} />;
  }
  if (issues.data.items.length === 0) return empty;
  return (
    <>
      <CutOffNotice list={issues.data} />
      <IssueList ref={list} label={label} groups={groups} itemProps={itemProps} />
      <BulkBar selection={selection} lookup={lookup} />
    </>
  );
}

export type Sort = Exclude<IssueSort, "number">;

/** Takes a stored value only if the screen still offers it. */
export function known<T extends string>(value: string, all: readonly T[]): T {
  return all.find((item) => item === value) ?? (all[0] as T);
}

export function GroupChoice({
  value,
  options,
  onChange,
}: {
  value: GroupBy;
  options: readonly GroupBy[];
  onChange: (next: GroupBy) => void;
}) {
  return (
    <DisplayChoice
      label={t("issues.display.group")}
      value={value}
      options={options.map((item) => ({ value: item, label: t(`issues.group.${item}`) }))}
      onChange={onChange}
    />
  );
}

export function SortChoice({
  value,
  options,
  onChange,
}: {
  value: Sort;
  options: readonly Sort[];
  onChange: (next: Sort) => void;
}) {
  return (
    <DisplayChoice
      label={t("issues.display.sort")}
      value={value}
      options={options.map((item) => ({ value: item, label: t(`issues.sort.${item}`) }))}
      onChange={onChange}
    />
  );
}
