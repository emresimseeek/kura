import type { UseQueryResult } from "@tanstack/react-query";
import { type ReactNode, useCallback, useMemo, useRef, useState } from "react";
import type { Issue, IssueList as IssueListData } from "@/api/types";
import { ErrorState } from "@/components/error-state";
import { t } from "@/i18n";
import { BulkBar } from "./bulk-bar";
import { DisplayChoice } from "./display-menu";
import type { DragAreaHandle } from "./drag";
import type { GroupBy, IssueGroup } from "./groups";
import { IssueList } from "./issue-list";
import type { Lookup } from "./lookup";
import { listRows, toggled } from "./nesting";
import { CutOffNotice } from "./screen";
import { useIssueItems } from "./selection";
import type { ShownFields } from "./shown-fields";
import type { Sort } from "./views";

/** The rows of the list and of "My issues", with selection, keys and the bulk bar. */
export function ListView({
  issues,
  groups,
  lookup,
  shown,
  label,
  empty,
  waiting,
  parentOf,
}: {
  issues: UseQueryResult<IssueListData>;
  groups: IssueGroup[];
  lookup: Lookup;
  shown: ShownFields;
  label: string;
  empty: ReactNode;
  /** Stands while the issues load. */
  waiting: ReactNode;
  /** Nests subtasks, see listRows. Keep it the same function while its answers stay the same. */
  parentOf?: (issue: Issue) => Issue | undefined;
}) {
  const list = useRef<DragAreaHandle>(null);
  const [collapsed, setCollapsed] = useState<ReadonlySet<string>>(new Set());
  const [folded, setFolded] = useState<ReadonlySet<string>>(new Set());
  const onFold = useCallback((id: string) => setFolded((before) => toggled(before, id)), []);

  const rows = useMemo(
    () => listRows(groups, { collapsed, folded, parentOf }),
    [groups, collapsed, folded, parentOf],
  );
  const order = useMemo(
    () => rows.flatMap((row) => (row.kind === "issue" && !row.context ? [row.issue] : [])),
    [rows],
  );
  const { selection, itemProps } = useIssueItems(order, lookup, shown, (id) =>
    list.current?.reveal(id),
  );

  if (issues.isPending) return waiting;
  if (issues.isError && !issues.data) {
    return <ErrorState error={issues.error} onRetry={() => void issues.refetch()} />;
  }
  if (issues.data.items.length === 0) return empty;
  return (
    <>
      <CutOffNotice list={issues.data} />
      <IssueList
        ref={list}
        label={label}
        rows={rows}
        collapsed={collapsed}
        onToggleGroup={(id) => setCollapsed(toggled(collapsed, id))}
        folded={folded}
        onFold={onFold}
        itemProps={itemProps}
      />
      <BulkBar selection={selection} lookup={lookup} />
    </>
  );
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
