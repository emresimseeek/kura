import { useMemo } from "react";
import { useIssues } from "@/api/issues";
import { useProjects } from "@/api/projects";
import { checksIssues } from "@/api/standards";
import { canWriteWorkspace } from "@/api/workspaces";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { persisted } from "@/lib/persisted";
import { DisplayMenu, DisplaySwitch } from "../display-menu";
import { IssueToolbar } from "../filter-bar";
import { hasFilters, splitNegation, useIssueFilters } from "../filters";
import { useGroups } from "../groups";
import { GroupChoice, ListView, SortChoice } from "../list-view";
import { useLookup, useProjectDetails } from "../lookup";
import { IssueScreen, NoIssues } from "../screen";
import { FieldsMenu, useShownFields } from "../shown-fields";
import { allDone, allQuery, allSort, known, ownSorts } from "../views";

const groupings = ["project", "category", "assignee", "due", "none"] as const;

const storedGroup = persisted<string>("all-issues-group", "project");

/** Every issue of the workspace, whoever it is assigned to. */
export default function AllIssuesRoute() {
  const workspace = useWorkspace();
  const projects = useProjects(workspace.id).data;
  const withStandards = projects?.some(checksIssues) ?? true;
  const { filters, setFilters } = useIssueFilters(withStandards ? [] : withoutStandards, "all");
  const groupBy = known(storedGroup.use(), groupings);
  const sort = known(allSort.use(), ownSorts);
  const done = allDone.use();

  const issues = useIssues(workspace.id, allQuery(filters, { sort, done }));
  const items = issues.data?.items;
  const projectIds = useMemo(() => (items ?? []).map((issue) => issue.project_id), [items]);
  const lookup = useLookup(workspace.id, useProjectDetails(projectIds));
  const groups = useGroups(items ?? noItems, groupBy, lookup);
  const fields = useShownFields("all-issues", workspace.id, undefined, withStandards);
  // With one project in view, a new issue most likely belongs there.
  const chosen = splitNegation(filters.project_id);
  const only = chosen.negated || chosen.values.length > 1 ? undefined : chosen.values[0];
  const create = canWriteWorkspace(workspace) ? { projectId: only } : null;

  return (
    <IssueScreen
      title={t("common.nav.allIssues")}
      create={create}
      tools={
        <IssueToolbar
          workspaceId={workspace.id}
          filters={filters}
          onChange={setFilters}
          display={
            <DisplayMenu>
              <GroupChoice value={groupBy} options={groupings} onChange={storedGroup.set} />
              <SortChoice value={sort} options={ownSorts} onChange={allSort.set} />
              <DisplaySwitch
                label={t("issues.display.done")}
                checked={done}
                onChange={allDone.set}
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
        label={t("common.nav.allIssues")}
        empty={
          <NoIssues
            filtered={hasFilters(filters)}
            onClear={() => setFilters({})}
            title={t("issues.empty.all")}
            description={t("issues.empty.allDescription")}
            create={create}
          />
        }
      />
    </IssueScreen>
  );
}

const noItems: never[] = [];
const withoutStandards = ["standard"] as const;
