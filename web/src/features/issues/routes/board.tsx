import { Link } from "@tanstack/react-router";
import { Archive, Ban, Ellipsis, IterationCw, Plus } from "lucide-react";
import { type ReactNode, useMemo, useRef, useState } from "react";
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
import type { Issue, IssueQuery, ProjectDetail, Sprint, Status } from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { StatusIcon } from "@/components/issue-icons";
import { Actions, ViewLine } from "@/components/layout";
import { BoardSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatDay, formatNumber, parseDay } from "@/lib/format";
import { persisted } from "@/lib/persisted";
import { cn } from "@/lib/utils";
import { BulkBar } from "../bulk-bar";
import { DisplayChoice, DisplayMenu } from "../display-menu";
import { DragArea, type DragAreaHandle, IssueCell, useDropState } from "../drag";
import { IssueToolbar, useEpics } from "../filter-bar";
import { hasFilters, priorities, useIssueFilters } from "../filters";
import { type IssueGroup, useGroups } from "../groups";
import { CardFace, cardHeight, IssueCard } from "../issue-card";
import { GroupHeading } from "../issue-list";
import { known, type Sort, SortChoice } from "../list-view";
import { canChangeStatus, type Lookup, useLookup, useParents } from "../lookup";
import { type NewIssueOptions, openNewIssue } from "../new-issue";
import { CutOffNotice, IssueScreen, NoIssues } from "../screen";
import { useIssueItems } from "../selection";
import { FieldsMenu, type ShownFields, useShownFields } from "../shown-fields";
import { ArchiveDoneDialog } from "../whole-status";

const lanes = ["none", "epic", "assignee", "priority"] as const;
type LaneBy = (typeof lanes)[number];

const sorts = ["rank", "priority", "due", "updated", "created", "title"] as const;

const storedSort = persisted<string>("board-sort", "rank");
const storedLanes = persisted<string>("board-lanes", "none");
const noItems: Issue[] = [];

export default function BoardRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  // The board has its own answer to these.
  const without = project.sprints_enabled ? (["sprint_id"] as const) : (["category"] as const);
  const { filters, setFilters } = useIssueFilters(without);
  const laneBy = known(storedLanes.use(), lanes);
  const sort = known(storedSort.use(), sorts);
  const sprints = useSprints(project.sprints_enabled ? project.id : undefined);
  const active = sprints.data?.find((sprint) => sprint.state === "active");

  const query: IssueQuery = {
    ...filters,
    project_id: project.id,
    ...(sort !== "rank" && { sort }),
    ...(project.sprints_enabled
      ? { sprint_id: ["active"] }
      : { category: ["todo", "in_progress", "done"] }),
  };
  const hasBoard = !project.sprints_enabled || active !== undefined;
  const issues = useIssues(workspace.id, query, { enabled: hasBoard });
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
    content = <BoardSkeleton />;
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
      create={create}
      tools={
        <IssueToolbar
          workspaceId={workspace.id}
          projectId={project.id}
          filters={filters}
          onChange={setFilters}
          without={without}
          display={
            <DisplayMenu>
              <DisplayChoice
                label={t("issues.display.lanes")}
                value={laneBy}
                options={lanes.map((item) => ({ value: item, label: t(`issues.group.${item}`) }))}
                onChange={storedLanes.set}
              />
              <SortChoice value={sort} options={sorts} onChange={storedSort.set} />
              <FieldsMenu label={t("issues.display.cardFields")} choice={fields} />
            </DisplayMenu>
          }
        />
      }
    >
      {active && <SprintBar sprint={active} today={lookup.today} />}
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
  const move = useMoveIssue();
  const update = useUpdateIssue();
  const [collapsed, setCollapsed] = useState<ReadonlySet<string>>(new Set());

  const columns = project.statuses.filter((status) => status.category !== "backlog");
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
  };

  // Equal widths that fill the area, within the limits of a readable card.
  const gridTemplateColumns = `repeat(${columns.length}, minmax(17rem, 25rem))`;
  const hidden = issues.length - shown.length;
  const [firstLane] = groups;
  const single = laneBy === "none";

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
        selection={selection}
        canDrop={canDrop}
        ordered={sort === "rank"}
        onDrop={onDrop}
        cellName={cellName}
        renderOverlay={(issue) => <CardFace {...itemProps(issue)} />}
        // Below the headings of the columns and above the bar for selected issues.
        className="scroll-pt-[calc(var(--gutter)+2.75rem)] scroll-pb-16"
      >
        {/* As wide as the area, or as the narrowest columns when they need more. */}
        <div className="flex min-h-full min-w-min flex-col">
          <div
            className={cn(
              "sticky top-0 z-20 grid gap-2 bg-background px-(--gutter) pt-(--gutter)",
              !single && "pb-4",
            )}
            style={{ gridTemplateColumns }}
          >
            {columns.map((status) => (
              <ColumnHeader
                key={status.id}
                project={project}
                status={status}
                count={shown.filter((issue) => issue.status_id === status.id).length}
                cell={cellId(firstLane?.id ?? "", status.id)}
                single={single}
                create={create && { ...create, statusId: status.id }}
              />
            ))}
          </div>
          {groups.map((lane, row) => (
            <div key={lane.id} className={cn("flex flex-col", single && "flex-1")}>
              {!single && (
                <GroupHeading
                  group={lane}
                  open={!collapsed.has(lane.id)}
                  onToggle={() => toggle(lane.id)}
                  className={cn("sticky left-0 w-[min(100%,100cqw)] border-t")}
                />
              )}
              {!collapsed.has(lane.id) && (
                <div
                  className={cn(
                    "grid flex-1 gap-2 px-(--gutter)",
                    !single && "py-4",
                    row === groups.length - 1 && "pb-(--gutter)",
                  )}
                  style={{ gridTemplateColumns }}
                >
                  {columns.map((status, column) => (
                    <BoardCell
                      key={status.id}
                      id={cellId(lane.id, status.id)}
                      row={row}
                      column={column}
                      label={cellName(cellId(lane.id, status.id))}
                      // Without lanes a column and its heading are one box.
                      className={single ? "rounded-t-none" : "pt-2"}
                      items={cellItems(lane, status)}
                      itemProps={itemProps}
                    />
                  ))}
                </div>
              )}
            </div>
          ))}
        </div>
      </DragArea>
      <BulkBar selection={selection} lookup={lookup} />
    </>
  );
}

/** Why an issue does not stay where it was dropped, with the way to change that. */
function explainSort(sort: Sort) {
  toast(t("issues.board.sorted", { sort: t(`issues.sort.${sort}`) }), {
    id: "board-sorted",
    description: t("issues.board.sortedDescription"),
    action: { label: t("issues.board.useRank"), onClick: () => storedSort.set("rank") },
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
  single,
  create,
}: {
  project: ProjectDetail;
  status: Status;
  count: number;
  /** The issues follow at once, not under the heading of a lane. */
  single: boolean;
  /** Any cell of the column, because the rules are the same in every lane. */
  cell: string;
  create: NewIssueOptions | null;
}) {
  const { dragging, allowed } = useDropState(cell);
  return (
    <div
      className={cn(
        "flex h-9 min-w-0 items-center gap-2 rounded-lg bg-muted/50 px-2",
        single && "rounded-b-none",
      )}
    >
      <StatusIcon status={status} decorative />
      <h2 className="truncate font-medium">{status.name}</h2>
      <span className="text-muted-foreground text-xs tabular-nums">{formatNumber(count)}</span>
      {dragging && !allowed ? (
        <span className="ml-auto flex items-center gap-1 text-muted-foreground text-xs">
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
    </div>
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

function BoardCell({
  id,
  itemProps,
  className,
  ...cell
}: {
  id: string;
  row: number;
  column: number;
  label: string;
  items: Issue[];
  itemProps: ReturnType<typeof useIssueItems>["itemProps"];
  className?: string;
}) {
  const { allowed } = useDropState(id);
  return (
    <IssueCell
      {...cell}
      id={id}
      estimate={cardHeight}
      gap={8}
      render={(issue) => <IssueCard {...itemProps(issue)} />}
      className={cn(
        "min-h-20 min-w-0 rounded-lg bg-muted/50 px-2 pb-10 data-over:ring-2 data-over:ring-ring",
        !allowed && "opacity-40",
        className,
      )}
    />
  );
}
