import { useMemo } from "react";
import { useAccount } from "@/api/account";
import { useIssues } from "@/api/issues";
import { useProjects } from "@/api/projects";
import { checksIssues } from "@/api/standards";
import { canWriteWorkspace } from "@/api/workspaces";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { DisplayMenu, DisplaySwitch } from "../display-menu";
import { IssueToolbar } from "../filter-bar";
import { hasFilters, useIssueFilters } from "../filters";
import { useGroups } from "../groups";
import { GroupChoice, ListView, SortChoice } from "../list-view";
import { useLookup, useProjectDetails } from "../lookup";
import { IssueScreen, NoIssues } from "../screen";
import { FieldsMenu, useShownFields } from "../shown-fields";
import { MyRowsSkeleton } from "../skeletons";
import {
  known,
  ownDone,
  ownFilters,
  ownGroup,
  ownGroupings,
  ownQuery,
  ownSort,
  ownSorts,
  ownWithout,
} from "../views";

const withoutStandards = [...ownWithout, "standard"] as const;

/** What is assigned to the person, in every project of the workspace. */
export default function MyIssuesRoute() {
  const workspace = useWorkspace();
  const account = useAccount();
  const projects = useProjects(workspace.id).data;
  const withStandards = projects?.some(checksIssues) ?? true;
  const { filters, setFilters } = useIssueFilters(withStandards ? ownWithout : withoutStandards);
  const groupBy = known(ownGroup.use(), ownGroupings);
  const sort = known(ownSort.use(), ownSorts);
  const done = ownDone.use();

  const issues = useIssues(workspace.id, ownQuery(filters, { sort, done }));
  const items = issues.data?.items;
  const projectIds = useMemo(() => (items ?? []).map((issue) => issue.project_id), [items]);
  const lookup = useLookup(workspace.id, useProjectDetails(projectIds));
  const groups = useGroups(items ?? noItems, groupBy, lookup, { projects });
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
          added={ownFilters}
          without={ownWithout}
          display={
            <DisplayMenu>
              <GroupChoice value={groupBy} options={ownGroupings} onChange={ownGroup.set} />
              <SortChoice value={sort} options={ownSorts} onChange={ownSort.set} />
              <DisplaySwitch
                label={t("issues.display.done")}
                checked={done}
                onChange={ownDone.set}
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
        waiting={<MyRowsSkeleton workspaceId={workspace.id} withStandards={withStandards} />}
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
