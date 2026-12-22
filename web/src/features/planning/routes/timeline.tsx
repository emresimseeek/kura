import { ChartNoAxesGantt, SearchX } from "lucide-react";
import { useCallback, useState } from "react";
import { useIssues, useUpdateIssue } from "@/api/issues";
import { canWriteProject } from "@/api/projects";
import type { Issue } from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import {
  CutOffNotice,
  DisplayMenu,
  DisplaySwitch,
  hasFilters,
  IssueToolbar,
  openNewIssue,
  useIssueFilters,
} from "@/features/issues";
import { timelineDone, timelineQuery } from "@/features/issues/views";
import { TopBar, useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { persisted } from "@/lib/persisted";
import { type DateChange, DatesDialog } from "../dates-dialog";
import { spanOf } from "../timeline/rows";
import { dayNumber, spanText } from "../timeline/scale";
import { TimelineView } from "../timeline/timeline-view";

const showLinks = persisted("timeline-links", false);
const none: Issue[] = [];

export default function TimelineRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const { filters, setFilters } = useIssueFilters();
  const done = timelineDone.use();
  const links = showLinks.use();
  const { mutate } = useUpdateIssue();
  const [editing, setEditing] = useState<Issue | null>(null);
  const [announcement, setAnnouncement] = useState("");
  const query = useIssues(workspace.id, timelineQuery(project, filters, done));
  const issues = query.data?.items ?? none;

  const save = useCallback(
    (change: DateChange) => {
      mutate(change);
      const issue = issues.find((item) => item.id === change.id);
      const span = issue && spanOf({ ...issue, ...change });
      if (!span) return;
      const now = dayNumber(new Date().toISOString().slice(0, 10));
      setAnnouncement(t("planning.calendar.moved", { key: issue.key, date: spanText(span, now) }));
    },
    [mutate, issues],
  );

  return (
    <>
      <TopBar title={t("common.nav.timeline")} />
      <IssueToolbar
        workspaceId={workspace.id}
        projectId={project.id}
        filters={filters}
        onChange={setFilters}
        display={
          <DisplayMenu>
            <DisplaySwitch
              label={t("issues.display.done")}
              checked={done}
              onChange={timelineDone.set}
            />
            <DisplaySwitch
              label={t("planning.timeline.links")}
              checked={links}
              onChange={showLinks.set}
            />
          </DisplayMenu>
        }
      />
      <CutOffNotice list={query.data} />
      <p className="sr-only" aria-live="polite">
        {announcement}
      </p>
      <TimelineView
        key={project.id}
        project={project}
        issues={issues}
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
          ) : query.isPending ? (
            <ListSkeleton />
          ) : (
            <NoRows
              filtered={hasFilters(filters)}
              onClear={() => setFilters({})}
              onShowDone={done ? undefined : () => timelineDone.set(true)}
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
  onShowDone,
  create,
}: {
  filtered: boolean;
  onClear: () => void;
  /** Without it finished issues are shown already. */
  onShowDone?: () => void;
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
          {onShowDone && (
            <Button variant="outline" onClick={onShowDone}>
              {t("issues.display.done")}
            </Button>
          )}
        </>
      }
    />
  );
}
