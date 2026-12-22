import { useVirtualizer } from "@tanstack/react-virtual";
import { type Ref, useImperativeHandle, useMemo, useState } from "react";
import { GroupHeader, ScrollArea } from "@/components/layout";
import { t } from "@/i18n";
import { formatNumber } from "@/lib/format";
import type { DragAreaHandle } from "./drag";
import type { IssueGroup } from "./groups";
import { IssueRow } from "./issue-row";
import { PanelLink } from "./marks";
import { rowHeight } from "./measures";
import type { ListRow } from "./nesting";
import type { useIssueItems } from "./selection";

interface IssueListProps {
  ref: Ref<DragAreaHandle>;
  label: string;
  rows: ListRow[];
  /** The groups whose rows are hidden. */
  collapsed: ReadonlySet<string>;
  onToggleGroup: (id: string) => void;
  folded: ReadonlySet<string>;
  /** Stays the same function, so that rows do not render again. */
  onFold: (id: string) => void;
  itemProps: ReturnType<typeof useIssueItems>["itemProps"];
}

/** The height of a GroupHeader in pixels. */
const groupHeight = 36;

/** Rows under collapsible headings. Only the visible ones are rendered. */
export function IssueList({
  ref,
  label,
  rows,
  collapsed,
  onToggleGroup,
  folded,
  onFold,
  itemProps,
}: IssueListProps) {
  const [scroller, setScroller] = useState<HTMLElement | null>(null);
  // Lists without subtasks need no room for the button that folds them.
  const nests = useMemo(() => rows.some((row) => row.kind === "issue" && row.children > 0), [rows]);

  const virtualizer = useVirtualizer({
    count: rows.length,
    getScrollElement: () => scroller,
    estimateSize: (index) => (rows[index]?.kind === "group" ? groupHeight : rowHeight),
    getItemKey: (index) => rows[index]?.key ?? index,
    overscan: 10,
    useFlushSync: false,
  });

  useImperativeHandle(ref, () => ({
    reveal: (id) => {
      const index = rows.findIndex((row) => row.key === id);
      if (index >= 0) virtualizer.scrollToIndex(index, { align: "center" });
    },
  }));

  const levelOf = (row: ListRow & { kind: "issue" }) => {
    if (!nests) return undefined;
    if (row.nested) return "child";
    if (row.children === 0) return "plain";
    return folded.has(row.issue.id) ? "folded" : "unfolded";
  };

  return (
    <ScrollArea ref={setScroller} tabIndex={-1} belowBar>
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
                <IssueRow
                  {...itemProps(row.issue)}
                  level={levelOf(row)}
                  onFold={onFold}
                  context={row.context}
                />
              ) : (
                <GroupHeading
                  group={row.group}
                  open={!collapsed.has(row.group.id)}
                  onToggle={() => onToggleGroup(row.group.id)}
                />
              )}
            </li>
          );
        })}
      </ul>
    </ScrollArea>
  );
}

/** The heading of a group or swimlane. It folds the issues below it. */
export function GroupHeading({
  group,
  ...props
}: {
  group: IssueGroup;
  open: boolean;
  onToggle: () => void;
  className?: string;
}) {
  return (
    <GroupHeader
      {...props}
      title={group.title}
      icon={group.icon}
      facts={
        <>
          <span>{formatNumber(group.items.length)}</span>
          {group.epic && (
            <PanelLink
              issueKey={group.epic.key}
              className="rounded-sm underline underline-offset-4 outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
            >
              {t("issues.epic.open")}
            </PanelLink>
          )}
        </>
      }
    />
  );
}
