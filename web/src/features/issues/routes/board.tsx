import { Link, useLocation } from "@tanstack/react-router";
import { Archive, Ban, Ellipsis, IterationCw, Plus } from "lucide-react";
import { type ReactNode, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { toast } from "sonner";
import {
  aboveFirst,
  type IssueUpdate,
  useIssues,
  useMoveIssue,
  useUpdateIssue,
} from "@/api/issues";
import { useSprints } from "@/api/planning";
import { canWriteProject } from "@/api/projects";
import type { Issue, ProjectDetail, Sprint, Status } from "@/api/types";
import {
  boardClass,
  boardColumns,
  ColumnHeading,
  cardsClass,
  columnClass,
  columnSides,
  laneClass,
  laneHeadClass,
} from "@/components/board";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { Actions, ViewLine } from "@/components/layout";
import { ShareButton } from "@/components/share-button";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { useProject, useWorkspace } from "@/features/shell";
import { useRemember } from "@/hooks/use-remember";
import { t } from "@/i18n";
import { formatDay, parseDay } from "@/lib/format";
import { currentSharePath } from "@/lib/short-link";
import { cn } from "@/lib/utils";
import { hasAssigneeFilter, withoutAssigneeFilter } from "../assignee-faces";
import { BulkBar } from "../bulk-bar";
import { DisplayChoice, DisplayMenu } from "../display-menu";
import { DragArea, type DragAreaHandle, IssueCell, useDropState, useNear } from "../drag";
import { IssueToolbar, useEpics } from "../filter-bar";
import { hasFilters, priorities, useIssueFilters } from "../filters";
import { type IssueGroup, useGroups } from "../groups";
import { CardFace, IssueCard } from "../issue-card";
import { GroupHeading } from "../issue-list";
import { SortChoice } from "../list-view";
import { canChangeStatus, type Lookup, useLookup, useParents } from "../lookup";
import { cardHeight } from "../measures";
import { type NewIssueOptions, openNewIssue } from "../new-issue";
import { CutOffNotice, IssueScreen, NoIssues } from "../screen";
import { useIssueItems } from "../selection";
import { FieldsMenu, type ShownFields, useShownFields } from "../shown-fields";
import { BoardSkeleton, SprintBarSkeleton } from "../skeletons";
import {
  boardLaneBy,
  boardLanes,
  boardQuery,
  boardSort,
  boardStatuses,
  boardWithout,
  known,
  type LaneBy,
  projectSorts,
  type Sort,
  sprintBefore,
} from "../views";
import { ArchiveDoneDialog } from "../whole-status";

const noItems: Issue[] = [];

/** The folded lanes of each board, for who comes back to it. */
const foldedLanes = new Map<string, ReadonlySet<string>>();

/** Too little height for lanes that scroll inside an area that scrolls, such as a phone on its side. */
const lowWindow = window.matchMedia("(height < 30rem)");
const followHeight = (onChange: () => void) => {
  lowWindow.addEventListener("change", onChange);
  return () => lowWindow.removeEventListener("change", onChange);
};

export default function BoardRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const without = boardWithout(project);
  const { filters, setFilters } = useIssueFilters(without);
  const sharePath = useLocation({
    select: (location) => currentSharePath(location.pathname, location.searchStr, ["issue"]),
  });
  const laneBy = known(boardLaneBy.use(), boardLanes);
  const sort = known(boardSort.use(), projectSorts);
  const sprints = useSprints(project.sprints_enabled ? project.id : undefined);
  const active = sprints.data?.find((sprint) => sprint.state === "active");

  const sprintsKnown = !project.sprints_enabled || sprints.data !== undefined;
  const address = `${workspace.slug}/${project.key}`;
  useRemember(sprintBefore, address, sprintsKnown ? active !== undefined : undefined);

  const query = boardQuery(project, filters, sort);
  const hasBoard = !project.sprints_enabled || active !== undefined;
  const hasAssignee = hasAssigneeFilter(filters);
  const issues = useIssues(workspace.id, query, { enabled: hasBoard });
  const assigneeSource = useIssues(
    workspace.id,
    boardQuery(project, withoutAssigneeFilter(filters), sort),
    { enabled: hasBoard && hasAssignee },
  );
  const columnIds = useMemo(
    () => new Set(boardStatuses(project.statuses).map((status) => status.id)),
    [project.statuses],
  );
  const assigneeItems = useMemo(() => {
    const items = hasAssignee
      ? (assigneeSource.data?.items ?? issues.data?.items)
      : issues.data?.items;
    return items?.filter((issue) => columnIds.has(issue.status_id));
  }, [hasAssignee, assigneeSource.data?.items, issues.data?.items, columnIds]);
  const projects = useMemo(() => [project], [project]);
  const fields = useShownFields("board", project.id, project);
  const epics = useEpics(workspace.id, project).data?.items;
  const parents = useParents(fields.shown.has("parent"), issues.data?.items, epics);
  const lookup = useLookup(workspace.id, projects, { sprints: sprints.data, parents });
  const create = canWriteProject(project) ? { projectId: project.id, sprintId: active?.id } : null;

  let content: ReactNode;
  if (sprints.isError && !sprints.data) {
    content = <ErrorState error={sprints.error} onRetry={() => void sprints.refetch()} />;
  } else if (sprints.data && !active) {
    content = <NoSprint project={project} />;
  } else if (issues.isError && !issues.data) {
    content = <ErrorState error={issues.error} onRetry={() => void issues.refetch()} />;
  } else if (!issues.data) {
    content = <BoardSkeleton statuses={project.statuses} create={create !== null} />;
  } else if (issues.data.items.length === 0) {
    content = (
      <NoIssues
        filtered={hasFilters(filters)}
        onClear={() => setFilters({})}
        title={t(active ? "issues.empty.sprint" : "issues.empty.board")}
        description={t(active ? "issues.empty.sprintDescription" : "issues.empty.boardDescription")}
        create={create}
      />
    );
  } else {
    content = (
      <>
        <CutOffNotice list={issues.data} />
        <Board
          name={`board/${project.id}/${laneBy}/${JSON.stringify(filters)}`}
          project={project}
          issues={issues.data.items}
          epics={epics}
          laneBy={laneBy}
          sort={sort}
          lookup={lookup}
          shown={fields.shown}
          create={create}
        />
      </>
    );
  }

  return (
    <IssueScreen
      title={t("common.nav.board")}
      actions={<ShareButton path={sharePath} />}
      create={create}
      tools={
        <IssueToolbar
          workspaceId={workspace.id}
          projectId={project.id}
          filters={filters}
          onChange={setFilters}
          without={without}
          assigneeItems={assigneeItems}
          display={
            <DisplayMenu>
              <DisplayChoice
                label={t("issues.display.lanes")}
                value={laneBy}
                options={boardLanes.map((item) => ({
                  value: item,
                  label: t(`issues.group.${item}`),
                }))}
                onChange={boardLaneBy.set}
              />
              <SortChoice value={sort} options={projectSorts} onChange={boardSort.set} />
              <FieldsMenu label={t("issues.display.cardFields")} choice={fields} />
            </DisplayMenu>
          }
        />
      }
    >
      {active && <SprintBar sprint={active} today={lookup.today} />}
      {project.sprints_enabled && sprints.isPending && <SprintBarSkeleton project={project} />}
      {content}
    </IssueScreen>
  );
}

function NoSprint({ project }: { project: ProjectDetail }) {
  const workspace = useWorkspace();
  const params = { slug: workspace.slug, projectKey: project.key };
  return (
    <EmptyState
      icon={IterationCw}
      title={t("issues.empty.noSprint")}
      description={t("issues.empty.noSprintDescription")}
      action={
        <>
          <Button asChild variant="outline">
            <Link to="/w/$slug/p/$projectKey/sprints" params={params}>
              {t("issues.sprint.open")}
            </Link>
          </Button>
          <Button asChild variant="ghost">
            <Link to="/w/$slug/p/$projectKey/backlog" params={params}>
              {t("issues.sprint.plan")}
            </Link>
          </Button>
        </>
      }
    />
  );
}

const dayLength = 24 * 60 * 60 * 1000;

function SprintBar({ sprint, today }: { sprint: Sprint; today: string }) {
  const left = sprint.end_date
    ? Math.round((parseDay(sprint.end_date).getTime() - parseDay(today).getTime()) / dayLength)
    : null;
  return (
    <ViewLine>
      <h2 className="min-w-0 truncate font-medium">{sprint.name}</h2>
      <p className="flex shrink-0 gap-3 text-muted-foreground text-xs tabular-nums">
        {sprint.start_date && sprint.end_date && (
          <span className="@max-xl:hidden">
            {formatDay(sprint.start_date)} – {formatDay(sprint.end_date)}
          </span>
        )}
        {left !== null && (
          <span className={cn(left < 0 && "text-destructive")}>
            {left < 0
              ? t("issues.sprint.late", { count: -left })
              : t("issues.sprint.left", { count: left })}
          </span>
        )}
        <span>
          {t("issues.sprint.progress", { done: sprint.done_count, total: sprint.issue_count })}
        </span>
      </p>
      {sprint.goal && (
        <p
          className="min-w-0 flex-1 truncate text-muted-foreground text-xs @max-xl:hidden"
          title={sprint.goal}
        >
          {sprint.goal}
        </p>
      )}
    </ViewLine>
  );
}

/** Cells are named by their lane and column. Neither ID holds a "/". */
const cellId = (laneId: string, statusId: string) => `${laneId}/${statusId}`;

interface BoardProps {
  /** Under which its scroll positions and folded lanes are kept. */
  name: string;
  project: ProjectDetail;
  issues: Issue[];
  epics: Issue[] | undefined;
  laneBy: LaneBy;
  sort: Sort;
  lookup: Lookup;
  shown: ShownFields;
  create: NewIssueOptions | null;
}

function Board({
  name,
  project,
  issues,
  epics,
  laneBy,
  sort,
  lookup,
  shown: fields,
  create,
}: BoardProps) {
  const workspace = useWorkspace();
  const area = useRef<DragAreaHandle>(null);
  const onBeforeRollback = (id: string) => area.current?.revert?.(id);
  const move = useMoveIssue({ onBeforeRollback });
  const update = useUpdateIssue({ onBeforeRollback });
  const [collapsed, setCollapsed] = useState<ReadonlySet<string>>(
    () => foldedLanes.get(name) ?? new Set(),
  );
  const low = useSyncExternalStore(followHeight, () => lowWindow.matches);

  const columns = boardStatuses(project.statuses);
  const columnIds = new Set(columns.map((status) => status.id));
  const shown = issues.filter((issue) => columnIds.has(issue.status_id));
  const groups = useGroups(shown, laneBy, lookup, { project, epics });
  const byStatus = new Map(
    groups.map((lane) => [
      lane.id,
      new Map(
        columns.map((status) => [
          status.id,
          lane.items.filter((issue) => issue.status_id === status.id),
        ]),
      ),
    ]),
  );
  const cellItems = (lane: IssueGroup, status: Status) =>
    byStatus.get(lane.id)?.get(status.id) ?? noItems;
  const openLanes = groups.filter((lane) => !collapsed.has(lane.id));
  const order = openLanes.flatMap((lane) => columns.flatMap((status) => cellItems(lane, status)));
  const { selection, itemProps } = useIssueItems(order, lookup, fields, (id) =>
    area.current?.reveal(id),
  );

  const readCell = (cell: string) => {
    const [laneId = "", statusId = ""] = cell.split("/");
    return {
      lane: groups.find((lane) => lane.id === laneId),
      status: columns.find((status) => status.id === statusId),
    };
  };
  const isIn = (lane: IssueGroup, issue: Issue) => lane.items.some((item) => item.id === issue.id);

  const canDrop = (cell: string, moving: Issue[]) => {
    const { lane, status } = readCell(cell);
    if (!lane || !status) return false;
    return moving.every(
      (issue) =>
        lookup.canWrite(issue) &&
        canChangeStatus(project, issue.status_id, status.id) &&
        // The epic of a subtask is that of its parent, and an epic has none.
        (laneBy !== "epic" || isIn(lane, issue) || lookup.type(issue)?.level === "standard"),
    );
  };

  const changeLane = (issue: Issue, lane: IssueGroup) => {
    const change = isIn(lane, issue) ? null : laneChange(laneBy, lane.id);
    if (change) update.mutate({ id: issue.id, ...change });
  };

  const onDrop = (cell: string, moving: Issue[], after: Issue | null) => {
    const { lane, status } = readCell(cell);
    if (!lane || !status) return;
    if (sort !== "rank") {
      const changed = moving.filter((issue) => issue.status_id !== status.id || !isIn(lane, issue));
      if (changed.length === 0) explainSort(sort);
      for (const issue of changed) {
        if (issue.status_id !== status.id) move.mutate({ id: issue.id, status_id: status.id });
        changeLane(issue, lane);
      }
      return;
    }
    let previous = after ?? aboveFirst(cellItems(lane, status), issues, moving);
    for (const issue of moving) {
      const status_id = issue.status_id === status.id ? undefined : status.id;
      move.mutate({ id: issue.id, after: previous, ...(status_id && { status_id }) });
      changeLane(issue, lane);
      previous = issue;
    }
  };

  const cellName = (cell: string) => {
    const { lane, status } = readCell(cell);
    return [status?.name, lane?.title].filter(Boolean).join(", ");
  };

  const toggle = (id: string) => {
    const next = new Set(collapsed);
    if (!next.delete(id)) next.add(id);
    setCollapsed(next);
    foldedLanes.set(name, next);
  };

  const hidden = issues.length - shown.length;
  const single = laneBy === "none";
  const counts = new Map<string, number>();
  for (const issue of shown) counts.set(issue.status_id, (counts.get(issue.status_id) ?? 0) + 1);

  /** cell is any cell of the column, because the rules are the same in every lane. */
  const heading = (status: Status, cell: string, className?: string) => (
    <ColumnHeader
      key={status.id}
      project={project}
      status={status}
      count={counts.get(status.id) ?? 0}
      cell={cell}
      create={create && { ...create, statusId: status.id }}
      className={className}
    />
  );
  const cellsOf = (lane: IssueGroup, row: number, props?: Partial<BoardCellProps>) =>
    columns.map((status, column) => {
      const id = cellId(lane.id, status.id);
      return (
        <BoardCell
          key={status.id}
          id={id}
          row={row}
          column={column}
          label={cellName(id)}
          items={cellItems(lane, status)}
          itemProps={itemProps}
          {...(single && { head: heading(status, id) })}
          {...props}
        />
      );
    });

  return (
    <>
      {hidden > 0 && (
        <p
          role="status"
          className="shrink-0 border-b px-(--gutter) py-1.5 text-muted-foreground text-xs"
        >
          {t("issues.board.inBacklog", { count: hidden })}{" "}
          <Link
            to="/w/$slug/p/$projectKey/backlog"
            params={{ slug: workspace.slug, projectKey: project.key }}
            className="text-foreground underline underline-offset-2"
          >
            {t("issues.board.showBacklog")}
          </Link>
        </p>
      )}
      <DragArea
        ref={area}
        name={name}
        selection={selection}
        canDrop={canDrop}
        ordered={sort === "rank"}
        onDrop={onDrop}
        cellName={cellName}
        renderOverlay={(issue) => <CardFace {...itemProps(issue)} />}
        className={cn(
          "scroll-px-(--gutter)",
          // What the bar for selected issues covers of the columns: one line, or two if narrow.
          selection.issues.length > 0 ? "[--bar:3.5rem] @max-3xl:[--bar:5.75rem]" : "[--bar:0px]",
          single
            ? "overflow-y-hidden"
            : // The scroll bar keeps its room. What is looked for stops below the headings of the
              // columns and above the bar for selected issues.
              "[scrollbar-gutter:stable] scroll-pt-[calc(var(--gutter)+3.25rem)] scroll-pb-[calc(var(--gutter)+var(--bar))]",
        )}
      >
        {single ? (
          <div className={boardClass} style={boardColumns(columns.length)}>
            {groups.map((lane, row) => cellsOf(lane, row))}
          </div>
        ) : (
          // As wide as the area, or as the narrowest columns when they need more.
          <div className="flex min-w-min flex-col pb-[calc(var(--gutter)-1rem+var(--bar))]">
            <div
              className={cn("sticky top-0 z-20 bg-background", laneHeadClass)}
              style={boardColumns(columns.length)}
            >
              {columns.map((status) =>
                heading(status, cellId(groups[0]?.id ?? "", status.id), columnClass),
              )}
            </div>
            {groups.map((lane, row) => (
              <Lane
                key={lane.id}
                lane={lane}
                open={!collapsed.has(lane.id)}
                onToggle={() => toggle(lane.id)}
                columns={columns.length}
                low={low}
              >
                {(near) => cellsOf(lane, row, { scrolls: !low, idle: !low && !near })}
              </Lane>
            ))}
          </div>
        )}
      </DragArea>
      <BulkBar selection={selection} lookup={lookup} className="bottom-(--gutter)" />
    </>
  );
}

/**
 * One group of issues across all columns. It is as high as its longest cell, up to a part of the
 * area, so that the next lane can be seen. Longer cells scroll by themselves.
 */
function Lane({
  lane,
  open,
  onToggle,
  columns,
  low,
  children,
}: {
  lane: IssueGroup;
  open: boolean;
  onToggle: () => void;
  columns: number;
  /** Then only the area scrolls. */
  low: boolean;
  children: (near: boolean) => ReactNode;
}) {
  const [ref, near] = useNear();
  return (
    <section aria-label={lane.title} className="flex flex-col">
      <GroupHeading
        group={lane}
        open={open}
        onToggle={onToggle}
        className="sticky left-0 w-[min(100%,var(--area-width))] border-t"
      />
      {open && (
        <div ref={ref} className="py-4">
          <div
            className={cn(
              laneClass,
              "grid-rows-[minmax(0,1fr)]",
              !low && "max-h-[max(16rem,0.6*var(--area-height))]",
            )}
            style={boardColumns(columns)}
          >
            {children(near)}
          </div>
        </div>
      )}
    </section>
  );
}

/** Why an issue does not stay where it was dropped, with the way to change that. */
function explainSort(sort: Sort) {
  toast(t("issues.board.sorted", { sort: t(`issues.sort.${sort}`) }), {
    id: "board-sorted",
    description: t("issues.board.sortedDescription"),
    action: { label: t("issues.board.useRank"), onClick: () => boardSort.set("rank") },
  });
}

/** What an issue takes over from the lane it is dropped in. */
function laneChange(laneBy: LaneBy, laneId: string): Omit<IssueUpdate, "id"> | null {
  switch (laneBy) {
    case "epic":
      return { parent_id: laneId };
    case "assignee":
      return { assignee_id: laneId };
    case "priority": {
      const priority = priorities.find((item) => item === laneId);
      return priority ? { priority } : null;
    }
    case "none":
      return null;
  }
}

function ColumnHeader({
  project,
  status,
  count,
  cell,
  create,
  className,
}: {
  project: ProjectDetail;
  status: Status;
  count: number;
  cell: string;
  create: NewIssueOptions | null;
  className?: string;
}) {
  const { dragging, allowed } = useDropState(cell);
  return (
    <ColumnHeading status={status} count={count} className={className}>
      {dragging && !allowed ? (
        <span className="ml-auto flex shrink-0 items-center gap-1 text-muted-foreground text-xs">
          <Ban aria-hidden="true" className="size-3.5" />
          {t("issues.board.refused")}
        </span>
      ) : (
        create && (
          <Actions className="text-muted-foreground">
            {status.category === "done" && <ColumnMenu project={project} status={status} />}
            <IconButton
              label={t("issues.board.add", { status: status.name })}
              onClick={() => void openNewIssue(create)}
            >
              <Plus aria-hidden="true" />
            </IconButton>
          </Actions>
        )
      )}
    </ColumnHeading>
  );
}

function ColumnMenu({ project, status }: { project: ProjectDetail; status: Status }) {
  const [archiving, setArchiving] = useState(false);
  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <IconButton label={t("issues.board.menu", { status: status.name })}>
            <Ellipsis aria-hidden="true" />
          </IconButton>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-60">
          <DropdownMenuItem onSelect={() => setArchiving(true)}>
            <Archive aria-hidden="true" />
            {t("issues.archiveAll.action")}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      <ArchiveDoneDialog
        project={project}
        status={status}
        open={archiving}
        onOpenChange={setArchiving}
      />
    </>
  );
}

interface BoardCellProps {
  id: string;
  row: number;
  column: number;
  label: string;
  items: Issue[];
  itemProps: ReturnType<typeof useIssueItems>["itemProps"];
  /** Without lanes a column and its heading are one box. */
  head?: ReactNode;
  scrolls?: boolean;
  idle?: boolean;
}

function BoardCell({ id, itemProps, head, scrolls = true, ...cell }: BoardCellProps) {
  const { allowed } = useDropState(id);
  return (
    <IssueCell
      {...cell}
      id={id}
      head={head}
      scrolls={scrolls}
      estimate={cardHeight}
      gap={8}
      placeholder="field"
      // Lanes show many cells at once, and only few cards of each.
      overscan={head ? 6 : 3}
      render={(issue) => <IssueCard {...itemProps(issue)} />}
      className={cn(
        columnClass,
        "data-over:ring-2 data-over:ring-ring",
        !head && "min-h-20",
        !head && !allowed && "opacity-40",
        !scrolls && ["py-2", columnSides],
      )}
      scrollerClassName={cn(
        head
          ? "-mt-1 scroll-pt-1 scroll-pb-[max(0.5rem,var(--bar))]"
          : // At the end of a cell the lanes go on.
            "scroll-py-2 overscroll-auto",
        head && !allowed && "opacity-40",
      )}
      contentClassName={
        head ? cn(cardsClass, "pb-[max(0.5rem,var(--bar))]") : cn(columnSides, "py-2")
      }
    />
  );
}
