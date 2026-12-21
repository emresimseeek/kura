import { useMemo, useState } from "react";
import { useIssues } from "@/api/issues";
import { useSprints } from "@/api/planning";
import { canWriteProject } from "@/api/projects";
import type { IssueQuery } from "@/api/types";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { persisted } from "@/lib/persisted";
import { DisplayMenu, DisplaySwitch } from "../display-menu";
import { IssueFilterBar, useEpics } from "../filter-bar";
import { hasFilters, useIssueFilters } from "../filters";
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
  const parents = useParents(fields.shown.has("parent"), items, epics);
  const lookup = useLookup(workspace.id, projects, { sprints, parents });
  const groups = useGroups(items ?? noItems, groupBy, lookup, { project, epics, sprints });
  const create = canWriteProject(project) ? { projectId: project.id } : null;

  return (
    <IssueScreen
      title={t("common.nav.list")}
      create={create}
      tools={
        <>
          <IssueFilterBar
            workspaceId={workspace.id}
            projectId={project.id}
            filters={filters}
            onChange={setFilters}
          />
          <DisplayMenu>
            <GroupChoice
              value={groupBy}
              options={groupings.filter((item) => item !== "sprint" || project.sprints_enabled)}
              onChange={storedGroup.set}
            />
            <SortChoice value={sort} options={sorts} onChange={storedSort.set} />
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
        </>
      }
    >
      <ListView
        issues={issues}
        groups={groups}
        lookup={lookup}
        shown={fields.shown}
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
