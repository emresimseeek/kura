import { useVirtualizer } from "@tanstack/react-virtual";
import { ChevronDown, ChevronRight } from "lucide-react";
import { type Ref, useImperativeHandle, useMemo, useState } from "react";
import type { Issue } from "@/api/types";
import { t } from "@/i18n";
import { formatNumber } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { DragAreaHandle } from "./drag";
import type { IssueGroup } from "./groups";
import { IssueRow, rowHeight } from "./issue-row";
import { PanelLink } from "./marks";
import type { useIssueItems } from "./selection";

type Row = { kind: "group"; group: IssueGroup } | { kind: "issue"; issue: Issue };

interface IssueListProps {
  ref: Ref<DragAreaHandle>;
  label: string;
  groups: IssueGroup[];
  itemProps: ReturnType<typeof useIssueItems>["itemProps"];
}

/** Rows under collapsible headings. Only the visible ones are rendered. */
export function IssueList({ ref, label, groups, itemProps }: IssueListProps) {
  const [scroller, setScroller] = useState<HTMLElement | null>(null);
  const [collapsed, setCollapsed] = useState<ReadonlySet<string>>(new Set());
  const headed = groups.length > 1 || groups.some((group) => group.title !== "");

  const rows = useMemo(
    () =>
      groups.flatMap((group): Row[] => [
        ...(headed ? [{ kind: "group" as const, group }] : []),
        ...(collapsed.has(group.id)
          ? []
          : group.items.map((issue) => ({ kind: "issue" as const, issue }))),
      ]),
    [groups, collapsed, headed],
  );

  const virtualizer = useVirtualizer({
    count: rows.length,
    getScrollElement: () => scroller,
    estimateSize: () => rowHeight,
    getItemKey: (index) => {
      const row = rows[index];
      return row?.kind === "issue" ? row.issue.id : `group-${row?.group.id}`;
    },
    overscan: 10,
    useFlushSync: false,
  });

  useImperativeHandle(ref, () => ({
    reveal: (id) => {
      const index = rows.findIndex((row) => row.kind === "issue" && row.issue.id === id);
      if (index >= 0) virtualizer.scrollToIndex(index, { align: "center" });
    },
  }));

  const toggle = (id: string) => {
    const next = new Set(collapsed);
    if (!next.delete(id)) next.add(id);
    setCollapsed(next);
  };

  return (
    <div ref={setScroller} className="min-h-0 flex-1 overflow-y-auto pb-16">
      <ul aria-label={label} className="relative" style={{ height: virtualizer.getTotalSize() }}>
        {virtualizer.getVirtualItems().map((item) => {
          const row = rows[item.index];
          if (!row) return null;
          return (
            <li
              key={item.key}
              className="absolute inset-x-0 top-0"
              style={{ height: item.size, transform: `translateY(${item.start}px)` }}
            >
              {row.kind === "issue" ? (
                <IssueRow {...itemProps(row.issue)} />
              ) : (
                <GroupHeading
                  group={row.group}
                  open={!collapsed.has(row.group.id)}
                  onToggle={() => toggle(row.group.id)}
                />
              )}
            </li>
          );
        })}
      </ul>
    </div>
  );
}

/** The heading of a group or swimlane. It folds the issues below it. */
export function GroupHeading({
  group,
  open,
  onToggle,
  className,
}: {
  group: IssueGroup;
  open: boolean;
  onToggle: () => void;
  className?: string;
}) {
  const Chevron = open ? ChevronDown : ChevronRight;
  return (
    <div className={cn("flex h-9 items-center border-b bg-muted/50", className)}>
      <h2 className="h-full min-w-0">
        <button
          type="button"
          aria-expanded={open}
          onClick={onToggle}
          className="flex h-full w-full min-w-0 items-center gap-2 px-3 text-left font-medium outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
        >
          <Chevron aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
          {group.icon}
          <span className="truncate">{group.title}</span>
          <span className="font-normal text-muted-foreground text-xs tabular-nums">
            {formatNumber(group.items.length)}
          </span>
        </button>
      </h2>
      {group.epic && (
        <PanelLink
          issueKey={group.epic.key}
          className="shrink-0 rounded-sm px-1.5 text-muted-foreground text-xs outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
        >
          {t("issues.epic.open")}
        </PanelLink>
      )}
    </div>
  );
}
