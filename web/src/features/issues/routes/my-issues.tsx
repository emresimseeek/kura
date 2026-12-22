import { useMemo } from "react";
import { useAccount } from "@/api/account";
import { useIssues } from "@/api/issues";
import { useProjects } from "@/api/projects";
import type { IssueQuery } from "@/api/types";
import { canWriteWorkspace } from "@/api/workspaces";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { persisted } from "@/lib/persisted";
import { DisplayMenu, DisplaySwitch } from "../display-menu";
import { IssueToolbar } from "../filter-bar";
import { hasFilters, useIssueFilters } from "../filters";
import { useGroups } from "../groups";
import { GroupChoice, known, ListView, SortChoice } from "../list-view";
import { useLookup, useProjectDetails } from "../lookup";
import { IssueScreen, NoIssues } from "../screen";
import { FieldsMenu, useShownFields } from "../shown-fields";

const groupings = ["category", "project", "priority", "due", "none"] as const;
const sorts = ["priority", "due", "updated", "created", "title"] as const;

const storedGroup = persisted<string>("my-issues-group", "category");
const storedSort = persisted<string>("my-issues-sort", "priority");
const showDone = persisted("my-issues-done", false);

const without = ["assignee_id"] as const;
const withoutStandards = [...without, "standard"] as const;

/** What is assigned to the person, in every project of the workspace. */
export default function MyIssuesRoute() {
  const workspace = useWorkspace();
  const account = useAccount();
  const projects = useProjects(workspace.id).data;
  const withStandards = projects?.some((project) => project.standards_enabled) ?? true;
  const { filters, setFilters } = useIssueFilters(withStandards ? without : withoutStandards);
  const groupBy = known(storedGroup.use(), groupings);
  const sort = known(storedSort.use(), sorts);
  const done = showDone.use();

  const query: IssueQuery = {
    ...filters,
    assignee_id: ["me"],
    sort,
    ...(done || filters.category ? {} : { category: ["!done"] }),
  };
  const issues = useIssues(workspace.id, query);
  const items = issues.data?.items;
  const projectIds = useMemo(() => (items ?? []).map((issue) => issue.project_id), [items]);
  const lookup = useLookup(workspace.id, useProjectDetails(projectIds));
  const groups = useGroups(items ?? noItems, groupBy, lookup);
  const fields = useShownFields("my-issues", workspace.id, undefined, withStandards);
  const create = canWriteWorkspace(workspace) ? { assigneeId: account.id } : null;

  return (
    <IssueScreen
      title={t("common.nav.myIssues")}
      create={create}
      tools={
        <IssueToolbar
          workspaceId={workspace.id}
          filters={filters}
          onChange={setFilters}
          without={without}
          display={
            <DisplayMenu>
              <GroupChoice value={groupBy} options={groupings} onChange={storedGroup.set} />
              <SortChoice value={sort} options={sorts} onChange={storedSort.set} />
              <DisplaySwitch
                label={t("issues.display.done")}
                checked={done}
                onChange={showDone.set}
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
        label={t("common.nav.myIssues")}
        empty={
          <NoIssues
            filtered={hasFilters(filters)}
            onClear={() => setFilters({})}
            title={t("issues.empty.mine")}
            description={t("issues.empty.mineDescription")}
            create={create}
          />
        }
      />
    </IssueScreen>
  );
}

const noItems: never[] = [];
