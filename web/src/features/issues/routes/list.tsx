import { useLocation } from "@tanstack/react-router";
import { useCallback, useMemo, useState } from "react";
import { useIssues } from "@/api/issues";
import { useSprints } from "@/api/planning";
import { canWriteProject } from "@/api/projects";
import type { Issue, ProjectDetail } from "@/api/types";
import { ShareButton } from "@/components/share-button";
import { GitHubWaiting } from "@/features/github-issues/box-line";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { currentSharePath } from "@/lib/short-link";
import { hasAssigneeFilter, withoutAssigneeFilter } from "../assignee-faces";
import { DisplayMenu, DisplaySwitch } from "../display-menu";
import { IssueToolbar, useEpics } from "../filter-bar";
import { hasFilters, useIssueFilters } from "../filters";
import { useGroups } from "../groups";
import { GroupChoice, ListView, SortChoice } from "../list-view";
import { useLookup, useParents } from "../lookup";
import { IssueScreen, NoIssues } from "../screen";
import { FieldsMenu, useShownFields } from "../shown-fields";
import { ListRowsSkeleton } from "../skeletons";
import {
  known,
  listDone,
  listGroup,
  listGroupings,
  listNested,
  listQuery,
  listSort,
  parentsQuery,
  projectSorts,
} from "../views";

export default function ListRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const { filters, setFilters } = useIssueFilters();
  const sharePath = useLocation({
    select: (location) => currentSharePath(location.pathname, location.searchStr, ["issue"]),
  });
  const groupBy = known(listGroup.use(), listGroupings);
  const sort = known(listSort.use(), projectSorts);
  const done = listDone.use();
  const [archived, setArchived] = useState(false);

  const hasAssignee = hasAssigneeFilter(filters);
  const issues = useIssues(workspace.id, listQuery(project, filters, { sort, done, archived }));
  const assigneeSource = useIssues(
    workspace.id,
    listQuery(project, withoutAssigneeFilter(filters), { sort, done, archived }),
    { enabled: hasAssignee },
  );
  const epics = useEpics(workspace.id, project).data?.items;
  const sprints = useSprints(project.sprints_enabled ? project.id : undefined).data;
  const projects = useMemo(() => [project], [project]);
  const items = issues.data?.items;
  const assigneeItems = hasAssignee ? (assigneeSource.data?.items ?? items) : items;
  const fields = useShownFields("list", project.id, project);
  const nested = listNested.use();
  const { parentOf, outside } = useNesting(project, items, nested);
  const parents = useParents(fields.shown.has("parent"), items, epics, outside);
  const lookup = useLookup(workspace.id, projects, { sprints, parents });
  const groups = useGroups(items ?? noItems, groupBy, lookup, {
    project,
    epics,
    sprints,
    parents: outside,
  });
  const create = canWriteProject(project) ? { projectId: project.id } : null;

  return (
    <IssueScreen
      title={t("common.nav.list")}
      actions={<ShareButton path={sharePath} />}
      create={create}
      tools={
        <IssueToolbar
          workspaceId={workspace.id}
          projectId={project.id}
          filters={filters}
          onChange={setFilters}
          assigneeItems={assigneeItems}
          display={
            <DisplayMenu>
              <GroupChoice
                value={groupBy}
                options={listGroupings.filter(
                  (item) => item !== "sprint" || project.sprints_enabled,
                )}
                onChange={listGroup.set}
              />
              <SortChoice value={sort} options={projectSorts} onChange={listSort.set} />
              <DisplaySwitch
                label={t("issues.display.nested")}
                checked={nested}
                onChange={listNested.set}
              />
              <DisplaySwitch
                label={t("issues.display.done")}
                checked={done}
                onChange={listDone.set}
              />
              <DisplaySwitch
                label={t("issues.display.archived")}
                checked={archived}
                onChange={setArchived}
              />
              <FieldsMenu label={t("issues.display.rowFields")} choice={fields} />
            </DisplayMenu>
          }
        />
      }
    >
      <GitHubWaiting />
      <ListView
        issues={issues}
        groups={groups}
        lookup={lookup}
        shown={fields.shown}
        parentOf={parentOf}
        label={t("common.nav.list")}
        waiting={<ListRowsSkeleton project={project} />}
        empty={
          <NoIssues
            filtered={hasFilters(filters)}
            onClear={() => setFilters({})}
            title={t(archived ? "issues.empty.archived" : "issues.empty.project")}
            description={t(
              archived ? "issues.empty.archivedDescription" : "issues.empty.projectDescription",
            )}
            create={archived ? null : create}
          />
        }
      />
    </IssueScreen>
  );
}

const noItems: never[] = [];

/**
 * Finds the parents of the subtasks in a list. outside holds the issues of the project that can be
 * one, loaded only when the filters leave out a parent that is needed.
 */
function useNesting(project: ProjectDetail, items: Issue[] = noItems, enabled: boolean) {
  const subtasks = useMemo(
    () => project.types.filter((type) => type.level === "subtask").map((type) => type.id),
    [project],
  );
  const listed = useMemo(() => new Map(items.map((issue) => [issue.id, issue])), [items]);
  const isNested = (issue: Issue) => issue.parent_id !== null && subtasks.includes(issue.type_id);
  const missing =
    enabled && items.some((issue) => isNested(issue) && !listed.has(issue.parent_id ?? ""));
  const others = useIssues(project.workspace_id, parentsQuery(project), {
    enabled: missing,
  }).data?.items;
  const outside = missing ? others : undefined;

  const above = useMemo(() => new Map(outside?.map((issue) => [issue.id, issue])), [outside]);
  const parentOf = useCallback(
    (issue: Issue) => {
      if (!issue.parent_id || !subtasks.includes(issue.type_id)) return undefined;
      return listed.get(issue.parent_id) ?? above.get(issue.parent_id);
    },
    [subtasks, listed, above],
  );
  return { parentOf: enabled ? parentOf : undefined, outside };
}
