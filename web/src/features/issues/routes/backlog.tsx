import { Ellipsis, Plus, SquareKanban } from "lucide-react";
import { type ReactNode, useMemo, useRef, useState } from "react";
import { aboveFirst, compareRank, useBulkIssues, useIssues, useMoveIssue } from "@/api/issues";
import { useSprints } from "@/api/planning";
import { canWriteProject } from "@/api/projects";
import type { Issue, ProjectDetail, Sprint } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { GroupHeader } from "@/components/layout";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { GitHubWaiting } from "@/features/github-issues/box-line";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatDay, formatNumber } from "@/lib/format";
import { cn } from "@/lib/utils";
import { hasAssigneeFilter, withoutAssigneeFilter } from "../assignee-faces";
import { BulkBar } from "../bulk-bar";
import { reportFailed } from "../bulk-result";
import { DisplayMenu } from "../display-menu";
import { DragArea, type DragAreaHandle, IssueCell, useDropState } from "../drag";
import { IssueToolbar, useEpics } from "../filter-bar";
import { hasFilters, useIssueFilters } from "../filters";
import { CardFace } from "../issue-card";
import { DraggableRow } from "../issue-row";
import { canChangeStatus, type Lookup, useLookup, useParents } from "../lookup";
import { rowHeight } from "../measures";
import { type NewIssueOptions, openNewIssue } from "../new-issue";
import { CutOffNotice, IssueScreen, NoIssues } from "../screen";
import { useIssueItems } from "../selection";
import { FieldsMenu, type ShownFields, useShownFields } from "../shown-fields";
import { BacklogSkeleton } from "../skeletons";
import { backlogWithout, openSprints, plannedQuery, waitingQuery } from "../views";
import { MoveAllDialog } from "../whole-status";

/** The cell of issues without a sprint. */
const backlogId = "backlog";

export default function BacklogRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const { filters, setFilters } = useIssueFilters(backlogWithout);
  const withSprints = project.sprints_enabled;
  const sprints = useSprints(withSprints ? project.id : undefined);
  const open = useMemo(() => openSprints(sprints.data), [sprints.data]);

  const hasAssignee = hasAssigneeFilter(filters);
  const baseFilters = withoutAssigneeFilter(filters);
  const waiting = useIssues(workspace.id, waitingQuery(project, filters));
  const planned = useIssues(workspace.id, plannedQuery(project, filters, open), {
    enabled: open.length > 0,
  });
  const waitingBase = useIssues(workspace.id, waitingQuery(project, baseFilters), {
    enabled: hasAssignee,
  });
  const plannedBase = useIssues(workspace.id, plannedQuery(project, baseFilters, open), {
    enabled: hasAssignee && open.length > 0,
  });
  const projects = useMemo(() => [project], [project]);
  const fields = useShownFields("backlog", project.id, project);
  const epics = useEpics(workspace.id, project).data?.items;
  const parents = useParents(fields.shown.has("parent"), waiting.data?.items, epics);
  const lookup = useLookup(workspace.id, projects, { sprints: sprints.data, parents });
  const create = canWriteProject(project) ? { projectId: project.id } : null;

  const waitingItems = waiting.data?.items;
  const plannedItems = open.length > 0 ? planned.data?.items : undefined;
  const sections = useMemo(
    () => groupBySprint([...(waitingItems ?? []), ...(plannedItems ?? [])], open, project),
    [waitingItems, plannedItems, open, project],
  );
  const baseWaitingItems = hasAssignee ? (waitingBase.data?.items ?? waitingItems) : waitingItems;
  const basePlannedItems =
    open.length > 0
      ? hasAssignee
        ? (plannedBase.data?.items ?? plannedItems)
        : plannedItems
      : undefined;
  const assigneeItems = useMemo(() => {
    if (!baseWaitingItems && !basePlannedItems) return undefined;
    return groupBySprint(
      [...(baseWaitingItems ?? []), ...(basePlannedItems ?? [])],
      open,
      project,
    ).flatMap((section) => section.items);
  }, [baseWaitingItems, basePlannedItems, open, project]);

  const failed = [sprints, waiting, planned].find((query) => query.isError && !query.data);
  const loading =
    !waiting.data || (withSprints && !sprints.data) || (open.length > 0 && !planned.data);
  const empty = sections.every((section) => section.items.length === 0);

  return (
    <IssueScreen
      title={t("common.nav.backlog")}
      create={create && { ...create, statusId: backlogStatus(project)?.id }}
      tools={
        <IssueToolbar
          workspaceId={workspace.id}
          projectId={project.id}
          filters={filters}
          onChange={setFilters}
          without={backlogWithout}
          assigneeItems={assigneeItems}
          display={
            <DisplayMenu>
              <FieldsMenu label={t("issues.display.rowFields")} choice={fields} />
            </DisplayMenu>
          }
        />
      }
    >
      <GitHubWaiting />
      <CutOffNotice list={waiting.data} />
      {failed && <ErrorState error={failed.error} onRetry={() => void failed.refetch()} />}
      {!failed && loading && (
        <BacklogSkeleton project={project} sprints={sprints.data && open.map(({ name }) => name)} />
      )}
      {!failed && !loading && empty && (open.length === 0 || hasFilters(filters)) && (
        <NoIssues
          filtered={hasFilters(filters)}
          onClear={() => setFilters({})}
          title={t("issues.empty.backlog")}
          description={t("issues.empty.backlogDescription")}
          create={create && { ...create, statusId: backlogStatus(project)?.id }}
        />
      )}
      {!failed && !loading && !(empty && (open.length === 0 || hasFilters(filters))) && (
        <Backlog
          project={project}
          sections={sections}
          lookup={lookup}
          shown={fields.shown}
          create={create}
        />
      )}
    </IssueScreen>
  );
}

interface BacklogSection {
  id: string;
  sprint: Sprint | null;
  items: Issue[];
}

const backlogStatus = (project: ProjectDetail) =>
  project.statuses.find((status) => status.category === "backlog");
const todoStatus = (project: ProjectDetail) =>
  project.statuses.find((status) => status.category === "todo");

/**
 * Both lists show a change before the server answers, so an issue that moves to a sprint can be
 * in either of them. What counts is the sprint the issue names.
 */
function groupBySprint(issues: Issue[], open: Sprint[], project: ProjectDetail): BacklogSection[] {
  const unique = [...new Map(issues.map((issue) => [issue.id, issue])).values()].sort(compareRank);
  const categories = new Map(project.statuses.map((status) => [status.id, status.category]));
  const isWaiting = (issue: Issue) => {
    const category = categories.get(issue.status_id);
    if (!project.sprints_enabled) return category === "backlog";
    return issue.sprint_id === null && category !== "done";
  };
  return [
    ...open.map((sprint) => ({
      id: sprint.id,
      sprint,
      items: unique.filter((issue) => issue.sprint_id === sprint.id),
    })),
    { id: backlogId, sprint: null, items: unique.filter(isWaiting) },
  ];
}

function Backlog({
  project,
  sections,
  lookup,
  shown,
  create,
}: {
  project: ProjectDetail;
  sections: BacklogSection[];
  lookup: Lookup;
  shown: ShownFields;
  create: NewIssueOptions | null;
}) {
  const area = useRef<DragAreaHandle>(null);
  const move = useMoveIssue({ onBeforeRollback: (id) => area.current?.revert?.(id) });
  const bulk = useBulkIssues();
  const [emptying, setEmptying] = useState<BacklogSection | null>(null);
  const [movingAll, setMovingAll] = useState(false);
  const active = sections.find((section) => section.sprint?.state === "active")?.sprint;
  const [collapsed, setCollapsed] = useState<ReadonlySet<string>>(new Set());
  const order = useMemo(
    () => sections.flatMap((section) => (collapsed.has(section.id) ? [] : section.items)),
    [sections, collapsed],
  );
  const { selection, itemProps } = useIssueItems(order, lookup, shown, (id) =>
    area.current?.reveal(id),
  );

  /** An issue in a sprint is ready to start, and one that leaves it waits again. */
  const statusFor = (issue: Issue, sprintId: string): string | undefined => {
    const category = lookup.status(issue)?.category;
    const planned = sprintId !== backlogId;
    const target = planned ? todoStatus(project) : backlogStatus(project);
    const applies = category === (planned ? "backlog" : "todo");
    const allowed = target && canChangeStatus(project, issue.status_id, target.id);
    return applies && allowed ? target.id : undefined;
  };

  const onDrop = (sectionId: string, moving: Issue[], after: Issue | null) => {
    const items = sections.find((section) => section.id === sectionId)?.items ?? [];
    const all = sections.flatMap((section) => section.items);
    let previous = after ?? aboveFirst(items, all, moving);
    for (const issue of moving) {
      const stays = (issue.sprint_id ?? backlogId) === sectionId;
      const status_id = stays ? undefined : statusFor(issue, sectionId);
      move.mutate({
        id: issue.id,
        after: previous,
        ...(!stays && { sprint_id: sectionId === backlogId ? "" : sectionId }),
        ...(status_id && { status_id }),
      });
      previous = issue;
    }
  };

  /** The board shows the active sprint, or without sprints everything outside the backlog. */
  const moveToSprint = async (issues: Issue[], sprint: Sprint) => {
    const target = (issue: Issue) => statusFor(issue, sprint.id);
    // Begun together they are one change, which can be taken back as a whole.
    const results = await Promise.all(
      [...new Set(issues.map(target))].map((status_id) => {
        const ids = issues.filter((issue) => target(issue) === status_id).map(({ id }) => id);
        const change = { sprint_id: sprint.id, ...(status_id && { status_id }) };
        return bulk.mutateAsync({ ids, change });
      }),
    );
    results.forEach(reportFailed);
  };
  const canEmpty = (section: BacklogSection) =>
    create !== null &&
    section.items.length > 0 &&
    (project.sprints_enabled ? active !== undefined && section.sprint !== active : true);

  const nameOf = (id: string) =>
    sections.find((section) => section.id === id)?.sprint?.name ?? t("common.nav.backlog");
  const toggle = (id: string) => {
    const next = new Set(collapsed);
    if (!next.delete(id)) next.add(id);
    setCollapsed(next);
  };

  return (
    <>
      <DragArea
        ref={area}
        name={`backlog/${project.id}`}
        selection={selection}
        canDrop={(_section, moving) => moving.every(lookup.canWrite)}
        onDrop={onDrop}
        cellName={nameOf}
        renderOverlay={(issue) => (
          <div className="w-72">
            <CardFace {...itemProps(issue)} />
          </div>
        )}
        overlayMorph="fade"
        className="scroll-pt-9 scroll-pb-16 @max-3xl:scroll-pb-27 overflow-x-hidden"
      >
        <div className="beside-scrollbar pb-16 @max-3xl:pb-27">
          {sections.map((section, row) => (
            <section key={section.id} aria-label={nameOf(section.id)}>
              <SectionHeading
                section={section}
                name={nameOf(section.id)}
                open={!collapsed.has(section.id)}
                onToggle={() => toggle(section.id)}
                create={
                  create && {
                    ...create,
                    sprintId: section.sprint?.id,
                    statusId: section.sprint ? undefined : backlogStatus(project)?.id,
                  }
                }
                menu={
                  canEmpty(section) && (
                    <SectionMenu
                      name={nameOf(section.id)}
                      label={
                        active
                          ? t("issues.moveAll.toSprint", { name: active.name })
                          : t("issues.moveAll.action")
                      }
                      onMoveAll={() => (active ? setEmptying(section) : setMovingAll(true))}
                    />
                  )
                }
              />
              {!collapsed.has(section.id) && (
                <div className={cn("relative", section.items.length === 0 && "border-b")}>
                  {section.items.length === 0 && <EmptySection cell={section.id} />}
                  <IssueCell
                    id={section.id}
                    row={row}
                    column={0}
                    label={nameOf(section.id)}
                    items={section.items}
                    estimate={rowHeight}
                    render={(issue) => <DraggableRow {...itemProps(issue)} />}
                    className={cn(section.items.length === 0 && "min-h-9")}
                  />
                </div>
              )}
            </section>
          ))}
        </div>
      </DragArea>
      <BulkBar selection={selection} lookup={lookup} />
      <MoveAllDialog project={project} open={movingAll} onOpenChange={setMovingAll} />
      <ConfirmDialog
        open={emptying !== null}
        onOpenChange={(open) => !open && setEmptying(null)}
        destructive={false}
        title={t("issues.moveAll.toSprint", { name: active?.name ?? "" })}
        description={t("issues.moveAll.sprintDescription", {
          count: emptying?.items.length ?? 0,
          name: nameOf(emptying?.id ?? backlogId),
        })}
        confirmLabel={t("issues.moveAll.submit")}
        onConfirm={() => emptying && active && moveToSprint(emptying.items, active)}
      />
    </>
  );
}

function SectionMenu({
  name,
  label,
  onMoveAll,
}: {
  name: string;
  label: string;
  onMoveAll: () => void;
}) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <IconButton label={t("issues.backlog.menu", { name })}>
          <Ellipsis aria-hidden="true" />
        </IconButton>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-64">
        <DropdownMenuItem onSelect={onMoveAll}>
          <SquareKanban aria-hidden="true" />
          <span className="truncate">{label}</span>
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function EmptySection({ cell }: { cell: string }) {
  const { dragging } = useDropState(cell);
  return (
    <p className="pointer-events-none absolute inset-0 flex items-center px-(--gutter) text-muted-foreground">
      {t(dragging ? "issues.backlog.dropHere" : "issues.backlog.emptySection")}
    </p>
  );
}

function SectionHeading({
  section,
  name,
  open,
  onToggle,
  create,
  menu,
}: {
  section: BacklogSection;
  name: string;
  open: boolean;
  onToggle: () => void;
  create: NewIssueOptions | null;
  menu: ReactNode;
}) {
  const { sprint, items } = section;
  const points = items.reduce((sum, issue) => sum + (issue.estimate ?? 0), 0);
  return (
    <GroupHeader
      className="sticky top-0 z-20"
      title={name}
      open={open}
      onToggle={onToggle}
      facts={
        <>
          {sprint?.state === "active" && (
            <span className="font-medium text-foreground">{t("issues.sprint.active")}</span>
          )}
          {sprint?.start_date && sprint.end_date && (
            <span className="@max-xl:hidden">
              {formatDay(sprint.start_date)} – {formatDay(sprint.end_date)}
            </span>
          )}
          <span>{t("issues.backlog.count", { count: items.length })}</span>
          {points > 0 && (
            <span className="@max-xl:hidden">
              {t("issues.backlog.points", { points: formatNumber(points) })}
            </span>
          )}
        </>
      }
      actions={
        <>
          {menu}
          {create && (
            <IconButton
              label={t("issues.backlog.add", { name })}
              onClick={() => void openNewIssue(create)}
            >
              <Plus aria-hidden="true" />
            </IconButton>
          )}
        </>
      }
    />
  );
}
