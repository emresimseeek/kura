import { ChartNoAxesGantt, SearchX } from "lucide-react";
import { type ReactNode, useCallback, useMemo, useState } from "react";
import { useIssues, useUpdateIssue } from "@/api/issues";
import { useReleases, useSprints } from "@/api/planning";
import { canWriteProject } from "@/api/projects";
import type { Issue, Release, Sprint } from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { Button } from "@/components/ui/button";
import {
  CutOffNotice,
  DisplayMenu,
  DisplaySwitch,
  hasFilters,
  IssueToolbar,
  openNewIssue,
  useEpics,
  useIssueFilters,
} from "@/features/issues";
import { calendarQuery } from "@/features/issues/views";
import { TopBar, useProject, useWorkspace } from "@/features/shell";
import { useToday } from "@/hooks/use-today";
import { t } from "@/i18n";
import { persisted } from "@/lib/persisted";
import { type DateChange, DatesDialog } from "../dates-dialog";
import { spanOf } from "../timeline/rows";
import { dayNumber, spanText } from "../timeline/scale";
import { TimelineView } from "../timeline/timeline-view";
import { useWork } from "../use-work";
import { workByEpic } from "../work";

const showLinks = persisted("timeline-links", false);
const showEveryRow = persisted("timeline-every-row", false);
const showFinishedEpics = persisted("timeline-finished-epics", false);
const none: Issue[] = [];
const noSprints: Sprint[] = [];
const noReleases: Release[] = [];

export default function TimelineRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const { filters, setFilters } = useIssueFilters();
  const everyRow = showEveryRow.use();
  const finishedEpics = showFinishedEpics.use();
  const links = showLinks.use();
  const { mutate } = useUpdateIssue();
  const today = useToday();
  const [editing, setEditing] = useState<Issue | null>(null);
  const [announcement, setAnnouncement] = useState("");
  const query = useIssues(workspace.id, calendarQuery(project, filters));
  const issues = query.data?.items ?? none;
  const filtered = hasFilters(filters);

  const epicQuery = useEpics(workspace.id, project);
  const known = epicQuery.data?.items ?? none;
  const epics = useMemo(() => {
    const levels = new Map(project.types.map(({ id, level }) => [id, level]));
    const own = issues.filter(({ type_id }) => levels.get(type_id) === "epic");
    return [...new Map([...known, ...own].map((epic) => [epic.id, epic])).values()];
  }, [project.types, known, issues]);
  const works = useWork(project, issues);
  const groups = useMemo(() => workByEpic(works, epics), [works, epics]);
  const found = useMemo(
    () => (filtered ? new Set(issues.map(({ id }) => id)) : null),
    [filtered, issues],
  );

  const sprintQuery = useSprints(project.sprints_enabled ? project.id : undefined);
  const releaseQuery = useReleases(project.id);
  const sprints = sprintQuery.data ?? noSprints;
  const allReleases = releaseQuery.data ?? noReleases;
  const releases = useMemo(
    () => allReleases.filter(({ state }) => state !== "archived"),
    [allReleases],
  );

  const save = useCallback(
    (change: DateChange) => {
      mutate(change);
      const issue = [...issues, ...epics].find((item) => item.id === change.id);
      const span = issue && spanOf({ ...issue, ...change });
      if (!span) return;
      const date = spanText(span, dayNumber(today));
      setAnnouncement(t("planning.calendar.moved", { key: issue.key, date }));
    },
    [mutate, issues, epics, today],
  );

  const toolbar = (lead: ReactNode) => (
    <IssueToolbar
      workspaceId={workspace.id}
      projectId={project.id}
      filters={filters}
      onChange={setFilters}
      lead={lead}
      display={
        <DisplayMenu quiet>
          <DisplaySwitch
            label={t("planning.timeline.everyRow")}
            checked={everyRow}
            onChange={showEveryRow.set}
          />
          <DisplaySwitch
            label={t("planning.timeline.finishedEpics")}
            checked={finishedEpics}
            onChange={showFinishedEpics.set}
          />
          <DisplaySwitch
            label={t("planning.timeline.links")}
            checked={links}
            onChange={showLinks.set}
          />
        </DisplayMenu>
      }
    />
  );

  return (
    <>
      <TopBar title={t("common.nav.timeline")} />
      <CutOffNotice list={query.data} />
      <p className="sr-only" aria-live="polite">
        {announcement}
      </p>
      <TimelineView
        key={project.id}
        project={project}
        groups={groups}
        found={found}
        sprints={sprints}
        releases={releases}
        toolbar={toolbar}
        waiting={query.isPending || epicQuery.isLoading}
        plansWaiting={releaseQuery.isPending || (project.sprints_enabled && sprintQuery.isPending)}
        everyRow={everyRow}
        finishedEpics={finishedEpics}
        allLinks={links}
        onSave={save}
        onEdit={setEditing}
        empty={
          query.isError ? (
            <ErrorState
              error={query.error}
              onRetry={() => void query.refetch()}
              className="flex-1"
            />
          ) : (
            <NoRows
              filtered={filtered}
              onClear={() => setFilters({})}
              onShowEpics={
                epics.length > 0 && !finishedEpics ? () => showFinishedEpics.set(true) : undefined
              }
              create={
                canWriteProject(project)
                  ? () => void openNewIssue({ projectId: project.id })
                  : undefined
              }
            />
          )
        }
      />
      <DatesDialog issue={editing} onClose={() => setEditing(null)} onSave={save} />
    </>
  );
}

function NoRows({
  filtered,
  onClear,
  onShowEpics,
  create,
}: {
  filtered: boolean;
  onClear: () => void;
  /** There are only finished ones, which are hidden. */
  onShowEpics?: () => void;
  /** Without write access there is none. */
  create?: () => void;
}) {
  if (filtered) {
    return (
      <EmptyState
        className="flex-1"
        icon={SearchX}
        title={t("issues.empty.filtered")}
        description={t("issues.empty.filteredDescription")}
        action={
          <Button variant="outline" onClick={onClear}>
            {t("planning.clearFilters")}
          </Button>
        }
      />
    );
  }
  return (
    <EmptyState
      className="flex-1"
      icon={ChartNoAxesGantt}
      title={t("planning.timeline.emptyTitle")}
      description={t("planning.timeline.emptyDescription")}
      action={
        <>
          {create && (
            <Button variant="outline" onClick={create}>
              {t("issues.create.submit")}
            </Button>
          )}
          {onShowEpics && (
            <Button variant="outline" onClick={onShowEpics}>
              {t("planning.timeline.finishedEpics")}
            </Button>
          )}
        </>
      }
    />
  );
}
