import { useCallback, useMemo, useState } from "react";
import { useIssues } from "@/api/issues";
import { useSprints } from "@/api/planning";
import { canWriteProject } from "@/api/projects";
import type { Issue, IssueQuery, ProjectDetail } from "@/api/types";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { persisted } from "@/lib/persisted";
import { DisplayMenu, DisplaySwitch } from "../display-menu";
import { IssueToolbar, useEpics } from "../filter-bar";
import { hasFilters, useIssueFilters, withNegation } from "../filters";
import { useGroups } from "../groups";
import { GroupChoice, known, ListView, SortChoice } from "../list-view";
import { useLookup, useParents } from "../lookup";
import { IssueScreen, NoIssues } from "../screen";
import { FieldsMenu, useShownFields } from "../shown-fields";

const groupings = ["none", "status", "assignee", "priority", "type", "epic", "sprint"] as const;
const sorts = ["rank", "priority", "due", "updated", "created", "title"] as const;

const storedGroup = persisted<string>("list-group", "none");
const storedSort = persisted<string>("list-sort", "rank");
const showDone = persisted("list-done", true);
const nestSubtasks = persisted("list-nested", true);

export default function ListRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const { filters, setFilters } = useIssueFilters();
  const groupBy = known(storedGroup.use(), groupings);
  const sort = known(storedSort.use(), sorts);
  const done = showDone.use();
  const [archived, setArchived] = useState(false);

  const query: IssueQuery = {
    ...filters,
    project_id: project.id,
    sort,
    ...(done || filters.category || filters.status_id ? {} : { category: ["!done"] }),
    ...(archived ? { archived } : {}),
  };
  const issues = useIssues(workspace.id, query);
  const epics = useEpics(workspace.id, project).data?.items;
  const sprints = useSprints(project.sprints_enabled ? project.id : undefined).data;
  const projects = useMemo(() => [project], [project]);
  const items = issues.data?.items;
  const fields = useShownFields("list", project.id, project);
  const nested = nestSubtasks.use();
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
      create={create}
      tools={
        <IssueToolbar
          workspaceId={workspace.id}
          projectId={project.id}
          filters={filters}
          onChange={setFilters}
          display={
            <DisplayMenu>
              <GroupChoice
                value={groupBy}
                options={groupings.filter((item) => item !== "sprint" || project.sprints_enabled)}
                onChange={storedGroup.set}
              />
              <SortChoice value={sort} options={sorts} onChange={storedSort.set} />
              <DisplaySwitch
                label={t("issues.display.nested")}
                checked={nested}
                onChange={nestSubtasks.set}
              />
              <DisplaySwitch
                label={t("issues.display.done")}
                checked={done}
                onChange={showDone.set}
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
      <ListView
        issues={issues}
        groups={groups}
        lookup={lookup}
        shown={fields.shown}
        parentOf={parentOf}
        label={t("common.nav.list")}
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
  const others = useIssues(
    project.workspace_id,
    { project_id: project.id, type_id: withNegation(subtasks, true) },
    { enabled: missing },
  ).data?.items;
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
