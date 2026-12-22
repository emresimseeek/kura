import { useParams, useSearch } from "@tanstack/react-router";
import {
  Bell,
  Bookmark,
  Ellipsis,
  Link2,
  ListFilter,
  type LucideIcon,
  Plus,
  Search,
  SlidersHorizontal,
} from "lucide-react";
import { type CSSProperties, type ReactNode, useLayoutEffect, useState } from "react";
import { canWriteProject } from "@/api/projects";
import { markedAccount } from "@/api/session";
import type { Project, Status } from "@/api/types";
import { canWriteWorkspace } from "@/api/workspaces";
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
import {
  Actions,
  GroupHeader,
  ScrollArea,
  SplitPage,
  Toolbar,
  ViewLine,
} from "@/components/layout";
import { SearchField } from "@/components/search-field";
import {
  Allowed,
  Line,
  Loading,
  range,
  TextSkeleton,
  TwoLines,
  Waiting,
  widthOf,
} from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { useKnownProject, useKnownWorkspace } from "@/features/shell/scope";
import { TopBar } from "@/features/shell/top-bar";
import { t } from "@/i18n";
import { scrollbarWidth } from "@/lib/scrollbar";
import { cn } from "@/lib/utils";
import { type ShownFields, useShownFields } from "./fields";
import { type FilterName, filterPlace, filtersIn, remembered } from "./filter-values";
import {
  cardHeadClass,
  factClass,
  factGroupClass,
  factLabelClass,
  factsClass,
  issueCardClass,
  issuePanelClass,
  issuePanelHeadClass,
  issueRowClass,
  needRowClass,
  rowDueClass,
  rowKeyClass,
  rowLeadClass,
} from "./measures";
import {
  leadBarClass,
  leadToolsClass,
  savedLabelClass,
  toolbarChipsClass,
  toolbarSearchClass,
} from "./toolbar-classes";
import {
  allGroup,
  allGroupings,
  backlogWithout,
  boardLaneBy,
  boardLanes,
  boardStatuses,
  boardWithout,
  known,
  listGroup,
  listGroupings,
  listNested,
  ownGroup,
  ownGroupings,
  ownWithout,
  sprintBefore,
} from "./views";

const nothing = () => {};

// The frame

/** The screen of a view of issues: its bar, its tools and what it shows. Compare IssueScreen. */
export function IssueScreenSkeleton({
  title,
  canWrite,
  tools,
  children,
}: {
  title: string;
  /** Undefined until it is known. */
  canWrite: boolean | undefined;
  tools: ReactNode;
  children: ReactNode;
}) {
  return (
    <>
      <TopBar
        title={title}
        actions={
          <Allowed when={canWrite}>
            <Button>
              <Plus aria-hidden="true" />
              {t("issues.create.title")}
            </Button>
          </Allowed>
        }
      />
      {tools}
      {children}
    </>
  );
}

/** Compare IssueToolbar. The filters stand in the address or were used here last. */
export function IssueToolbarSkeleton({
  project,
  without = [],
  lead,
  beside,
}: {
  project?: Project;
  without?: readonly FilterName[];
  lead?: ReactNode;
  beside?: ReactNode;
}) {
  const workspace = useKnownWorkspace();
  const { filters: address } = useSearch({ strict: false });
  const last =
    remembered.use()[filterPlace(markedAccount() ?? "", (project ?? workspace)?.id ?? "")];
  const { q = "", ...others } = filtersIn(address ?? last, without);
  const inUse = Object.keys(others).length;
  const chips = inUse > 0 && (
    <Waiting className={toolbarChipsClass}>
      {range(inUse + 1).map((chip) => (
        <Skeleton key={chip} className="h-8 w-32 rounded-lg" />
      ))}
    </Waiting>
  );

  if (lead) {
    return (
      <div className={leadBarClass}>
        {lead}
        <Actions className={leadToolsClass}>
          {beside}
          <QuietTool icon={Search} />
          <QuietTool icon={ListFilter} />
          <QuietTool icon={Bookmark} />
          <QuietTool icon={SlidersHorizontal} />
        </Actions>
        {chips}
      </div>
    );
  }
  return (
    <Toolbar
      end={
        <>
          <Button variant="ghost" className="text-muted-foreground">
            <Bookmark aria-hidden="true" />
            <span className={savedLabelClass}>{t("issues.saved.menu")}</span>
          </Button>
          <Button variant="outline">
            <SlidersHorizontal aria-hidden="true" />
            {t("issues.display.menu")}
          </Button>
        </>
      }
    >
      <SearchField
        label={t("issues.filter.search")}
        value={q}
        onChange={nothing}
        className={toolbarSearchClass}
      />
      <Button variant="outline">
        <ListFilter aria-hidden="true" />
        {t("issues.filter.add")}
      </Button>
      {chips}
    </Toolbar>
  );
}

function QuietTool({ icon: Icon }: { icon: LucideIcon }) {
  return (
    <Button variant="ghost" size="icon">
      <Icon aria-hidden="true" />
    </Button>
  );
}

// Rows

/** Rows of issues. Compare IssueRow. */
export function IssueRowsSkeleton({
  shown,
  rows = 12,
  nests = false,
}: {
  shown: ShownFields;
  rows?: number;
  /** Subtasks stand below their parents, so there is room for the button that folds them. */
  nests?: boolean;
}) {
  return range(rows).map((row) => (
    <div key={row} className={issueRowClass}>
      <span className={rowLeadClass}>
        <Skeleton className="size-4 shrink-0 rounded-[4px]" />
        {shown.has("priority") && <Skeleton className="size-4 shrink-0" />}
        {shown.has("key") && (
          <span className={rowKeyClass}>
            <Line small width={44} />
          </span>
        )}
        {shown.has("status") && <Skeleton className="size-4 shrink-0 rounded-full" />}
        {nests && <span className="w-4 shrink-0" />}
        {shown.has("type") && <Skeleton className="size-4 shrink-0 @max-xl:hidden" />}
        <Line width={widthOf(row, 25, 70)} className="flex-1" />
      </span>
      {shown.has("due") && (
        <span className={cn("flex shrink-0", rowDueClass)}>
          <Line small width={40} />
        </span>
      )}
      {shown.has("assignee") && <Skeleton className="size-5 shrink-0 rounded-full" />}
    </div>
  ));
}

function GroupSkeleton({ title }: { title?: string }) {
  return (
    <GroupHeader
      open
      onToggle={nothing}
      title={title ?? <Line width={112} />}
      facts={<Line small width={16} />}
    />
  );
}

export function ListRowsSkeleton({ project }: { project?: Project }) {
  const { shown } = useShownFields("list", project?.id ?? "", project);
  const nested = listNested.use();
  const grouped = known(listGroup.use(), listGroupings) !== "none";
  return (
    <RowsArea>
      {grouped && <GroupSkeleton />}
      <IssueRowsSkeleton shown={shown} nests={nested} />
    </RowsArea>
  );
}

interface WorkspaceRowsProps {
  workspaceId: string;
  withStandards: boolean;
}

export function MyRowsSkeleton({ workspaceId, withStandards }: WorkspaceRowsProps) {
  const { shown } = useShownFields("my-issues", workspaceId, undefined, withStandards);
  const grouped = known(ownGroup.use(), ownGroupings) !== "none";
  return <GroupedRows grouped={grouped} shown={shown} />;
}

export function AllRowsSkeleton({ workspaceId, withStandards }: WorkspaceRowsProps) {
  const { shown } = useShownFields("all-issues", workspaceId, undefined, withStandards);
  const grouped = known(allGroup.use(), allGroupings) !== "none";
  return <GroupedRows grouped={grouped} shown={shown} />;
}

function GroupedRows({ grouped, shown }: { grouped: boolean; shown: ShownFields }) {
  return (
    <RowsArea>
      {grouped && <GroupSkeleton />}
      <IssueRowsSkeleton shown={shown} />
    </RowsArea>
  );
}

/** The sprints first, when the project has any, and then what waits. */
export function BacklogSkeleton({ project, sprints }: { project?: Project; sprints?: string[] }) {
  const { shown } = useShownFields("backlog", project?.id ?? "", project);
  // The groups below the first one stand where its rows end, and nobody knows yet how many it has.
  const first = sprints ? (sprints[0] ?? t("common.nav.backlog")) : undefined;
  const title = project?.sprints_enabled === false ? t("common.nav.backlog") : first;
  return (
    <RowsArea>
      <GroupSkeleton title={title} />
      <IssueRowsSkeleton shown={shown} rows={16} />
    </RowsArea>
  );
}

function RowsArea({ children }: { children: ReactNode }) {
  return (
    <ScrollArea tabIndex={-1}>
      <Loading>{children}</Loading>
    </ScrollArea>
  );
}

export function ListScreenSkeleton() {
  const project = useKnownProject();
  return (
    <IssueScreenSkeleton
      title={t("common.nav.list")}
      canWrite={project && canWriteProject(project)}
      tools={<IssueToolbarSkeleton project={project} />}
    >
      <ListRowsSkeleton project={project} />
    </IssueScreenSkeleton>
  );
}

export function BacklogScreenSkeleton() {
  const project = useKnownProject();
  return (
    <IssueScreenSkeleton
      title={t("common.nav.backlog")}
      canWrite={project && canWriteProject(project)}
      tools={<IssueToolbarSkeleton project={project} without={backlogWithout} />}
    >
      <BacklogSkeleton project={project} />
    </IssueScreenSkeleton>
  );
}

export function MyIssuesScreenSkeleton() {
  const workspace = useKnownWorkspace();
  return (
    <IssueScreenSkeleton
      title={t("common.nav.myIssues")}
      canWrite={workspace && canWriteWorkspace(workspace)}
      tools={<IssueToolbarSkeleton without={ownWithout} />}
    >
      <MyRowsSkeleton workspaceId={workspace?.id ?? ""} withStandards />
    </IssueScreenSkeleton>
  );
}

export function AllIssuesScreenSkeleton() {
  const workspace = useKnownWorkspace();
  return (
    <IssueScreenSkeleton
      title={t("common.nav.allIssues")}
      canWrite={workspace && canWriteWorkspace(workspace)}
      tools={<IssueToolbarSkeleton />}
    >
      <AllRowsSkeleton workspaceId={workspace?.id ?? ""} withStandards />
    </IssueScreenSkeleton>
  );
}

/** Compare NeedRow. */
export function NeedsYouSkeleton() {
  return (
    <Loading>
      <GroupHeader title={<Line width={112} />} facts={<Line small width={16} />} />
      {range(4).map((row) => (
        <div key={row} className={cn(needRowClass, "border-b")}>
          <Skeleton className="size-4 shrink-0" />
          <TwoLines index={row} />
        </div>
      ))}
    </Loading>
  );
}

export function NeedsYouScreenSkeleton() {
  return (
    <>
      <TopBar title={t("common.nav.needsYou")} />
      <ScrollArea tabIndex={-1} className="pb-(--gutter)">
        <NeedsYouSkeleton />
      </ScrollArea>
    </>
  );
}

// The board

/** How many cards stand in the columns, one after another. */
const cardCounts = [3, 2, 4, 1];

/** Cards of a board. Compare CardFace. */
export function CardsSkeleton({ shown, column }: { shown: ShownFields; column: number }) {
  const cards = cardCounts[column % cardCounts.length] ?? 1;
  return (
    <div className="grid gap-2">
      {range(cards).map((card) => (
        <div key={card} className={issueCardClass}>
          <div className={cardHeadClass}>
            {shown.has("type") && <Skeleton className="size-4" />}
            {shown.has("key") && <Line small width={44} />}
            {shown.has("assignee") && <Skeleton className="ml-auto size-5 rounded-full" />}
          </div>
          <Line width={widthOf(card + column, 50, 90)} />
          {shown.has("labels") && <Skeleton className="h-5 w-16 rounded-md" />}
        </div>
      ))}
    </div>
  );
}

/** The columns of the project as soon as they are known. Compare Board. */
export function BoardSkeleton({
  project,
  statuses = project?.statuses,
  create = false,
  columns: which = "board",
  laneBy = known(boardLaneBy.get(), boardLanes),
}: {
  project?: Pick<
    Project,
    "id" | "sprints_enabled" | "standards_enabled" | "dates_from" | "statuses"
  >;
  statuses?: Status[];
  /** Whether the columns offer a new issue. */
  create?: boolean;
  /** A public project shows its backlog as a column too. */
  columns?: "board" | "all";
  laneBy?: string;
}) {
  const { shown } = useShownFields("board", project?.id ?? "", project);
  // Its columns have more free room at their sides where a scroll bar takes some, as on the board.
  const [scrollbar] = useState(scrollbarWidth);
  const columns = statuses && (which === "all" ? statuses : boardStatuses(statuses));
  const count = columns?.length ?? (which === "all" ? 5 : 4); // Those of a new project.
  const heading = (column: number, className?: string) => {
    const status = columns?.[column];
    if (!status) {
      return (
        <div className={cn("flex h-9 shrink-0 items-center gap-2", columnSides, className)}>
          <Skeleton className="size-4 rounded-full" />
          <Line width={88} />
        </div>
      );
    }
    return (
      <ColumnHeading status={status} className={className}>
        {create && (
          <Actions inert aria-hidden="true" className="text-muted-foreground">
            {status.category === "done" && (
              <Button variant="ghost" size="icon-sm">
                <Ellipsis aria-hidden="true" />
              </Button>
            )}
            <Button variant="ghost" size="icon-sm">
              <Plus aria-hidden="true" />
            </Button>
          </Actions>
        )}
      </ColumnHeading>
    );
  };

  return (
    <div
      className="min-h-0 flex-1 overflow-hidden [container-type:size]"
      style={{ "--scrollbar": `${scrollbar}px` } as CSSProperties}
    >
      <Loading inert className="h-full">
        {laneBy === "none" ? (
          <div className={boardClass} style={boardColumns(count)}>
            {range(count).map((column) => (
              <div key={column} className={cn(columnClass, "flex flex-col overflow-hidden")}>
                {heading(column)}
                <div className={cn(cardsClass, "-mt-1")}>
                  <CardsSkeleton shown={shown} column={column} />
                </div>
              </div>
            ))}
          </div>
        ) : (
          <div className="flex min-w-min flex-col">
            <div className={laneHeadClass} style={boardColumns(count)}>
              {range(count).map((column) => (
                <div key={column}>{heading(column, columnClass)}</div>
              ))}
            </div>
            {range(2).map((lane) => (
              <div key={lane}>
                <div className="border-t">
                  <GroupSkeleton />
                </div>
                <div className="py-4">
                  <div className={laneClass} style={boardColumns(count)}>
                    {range(count).map((column) => (
                      <div key={column} className={cn(columnClass, columnSides, "py-2")}>
                        <CardsSkeleton shown={shown} column={column + lane} />
                      </div>
                    ))}
                  </div>
                </div>
              </div>
            ))}
          </div>
        )}
      </Loading>
    </div>
  );
}

/** The line of the active sprint, if the board had one last time or can have one. */
export function SprintBarSkeleton({ project }: { project?: Project }) {
  const { slug, projectKey } = useParams({ strict: false });
  const before = sprintBefore.use()[`${slug}/${projectKey}`];
  if (!(before ?? project?.sprints_enabled)) return null;
  return (
    <ViewLine>
      <Waiting className="flex items-center gap-3">
        <Line width={96} />
        <Line small width={160} />
      </Waiting>
    </ViewLine>
  );
}

export function BoardScreenSkeleton() {
  const project = useKnownProject();
  const canWrite = project && canWriteProject(project);
  return (
    <IssueScreenSkeleton
      title={t("common.nav.board")}
      canWrite={canWrite}
      tools={
        <IssueToolbarSkeleton project={project} without={project ? boardWithout(project) : []} />
      }
    >
      <SprintBarSkeleton project={project} />
      <BoardSkeleton project={project} create={canWrite} />
    </IssueScreenSkeleton>
  );
}

// One issue

/** What stands below the title. Where its parts end depends on the text, so only that is drawn. */
export function IssueRestSkeleton() {
  return <TextSkeleton lines={8} />;
}

/** The facts that every issue starts with. Which ones follow depends on it, so they have no name. */
const facts = [
  ["status", "assignee", "priority", "labels"],
  ["type", null, null, null, null],
] as const;

/** Compare Properties. */
function FactsSkeleton() {
  return (
    <div className={factsClass}>
      {facts.map((group) => (
        <div key={group[0]} className={factGroupClass}>
          {group.map((name, row) => (
            <div key={name ?? row} className={factClass}>
              <span className={factLabelClass}>
                {name ? (
                  t(`issues.field.${name}`)
                ) : (
                  <Waiting>
                    <Line width={widthOf(row, 45, 75)} />
                  </Waiting>
                )}
              </span>
              <Waiting className="flex h-8 min-w-0 flex-1 items-center">
                <Line width={widthOf(row, 40, 70)} />
              </Waiting>
            </div>
          ))}
        </div>
      ))}
    </div>
  );
}

/** Compare IssueView. */
export function IssueSkeleton() {
  return (
    <SplitPage
      head={
        <Waiting className="flex h-8 items-center">
          <Skeleton className="h-5 w-3/5" />
        </Waiting>
      }
      side={<FactsSkeleton />}
    >
      <IssueRestSkeleton />
    </SplitPage>
  );
}

/** Compare IssueActions. */
export function IssueActionsSkeleton() {
  return [Bell, Link2, Ellipsis].map((Icon) => (
    <Button
      key={Icon.displayName}
      variant="ghost"
      size="icon-sm"
      disabled
      className="disabled:opacity-100"
    >
      <Icon aria-hidden="true" />
    </Button>
  ));
}

export function IssuePageScreenSkeleton() {
  return (
    <>
      <TopBar
        title={t("common.nav.issue")}
        heading={false}
        unplaced
        actions={<IssueActionsSkeleton />}
      />
      <IssueSkeleton />
    </>
  );
}

let panels = 0;
/** Whether a panel stands already that only waits for its code. */
export const panelWaited = () => panels > 0;
/** How a panel comes in. */
export const issuePanelEntry = "fade-in slide-in-from-right-2 animate-in duration-150";

/** An issue beside the screen, before the code of the panel is there. Compare IssuePanel. */
export function IssuePanelSkeleton({ issueRef }: { issueRef: string }) {
  const [waited] = useState(panelWaited);
  // Before the panel itself is rendered for the first time, which asks for it.
  useLayoutEffect(() => {
    panels += 1;
    return () => {
      panels -= 1;
    };
  }, []);
  return (
    <aside
      inert
      aria-label={t("issues.panel.label", { key: issueRef })}
      className={cn(issuePanelClass, !waited && issuePanelEntry)}
    >
      <div className={issuePanelHeadClass}>
        <Waiting className="flex min-w-0 flex-1 items-center gap-2">
          <Skeleton className="size-4" />
          <Line width={64} />
        </Waiting>
      </div>
      <IssueSkeleton />
    </aside>
  );
}
