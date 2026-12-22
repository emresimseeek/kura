import { useNavigate, useSearch } from "@tanstack/react-router";
import { History } from "lucide-react";
import { useActivity } from "@/api/activity";
import { useFindUser } from "@/api/members";
import { useProjects } from "@/api/projects";
import { Choice } from "@/components/choice";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { ScrollArea, Toolbar } from "@/components/layout";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { TopBar, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { useActivityText } from "../activity-text";
import { DayGroups } from "../day-groups";
import { EntryRow } from "../entry-row";

/** /w/$slug/activity?project=: what happened to the issues and pages of a workspace. */
export default function ActivityRoute() {
  const workspace = useWorkspace();
  const { project: chosen } = useSearch({ strict: false }) as { project?: string };
  const navigate = useNavigate();
  const projects = useProjects(workspace.id);
  const activity = useActivity(workspace.id, chosen);
  const entries = activity.data?.pages.flat() ?? [];
  const findUser = useFindUser(workspace.id);
  const describe = useActivityText(workspace.id);

  const choose = (project: string | undefined) =>
    void navigate({
      to: ".",
      search: (current: object) => ({ ...current, project }),
      replace: true,
    });

  return (
    <>
      <TopBar title={t("common.nav.activity")} />
      <Toolbar>
        <Choice
          label={t("planning.project")}
          value={chosen ?? "all"}
          onChange={(value) => choose(value === "all" ? undefined : value)}
          options={[
            { value: "all", label: t("planning.search.allProjects") },
            ...(projects.data ?? []).map((item) => ({ value: item.id, label: item.name })),
          ]}
        />
      </Toolbar>
      <ScrollArea tabIndex={-1} className="pb-(--gutter)">
        {activity.isPending && <ListSkeleton />}
        {activity.isError && (
          <ErrorState error={activity.error} onRetry={() => void activity.refetch()} />
        )}
        {activity.data && entries.length === 0 && (
          <EmptyState
            icon={History}
            title={t("planning.activity.emptyTitle")}
            description={t("planning.activity.emptyDescription")}
            action={
              chosen && (
                <Button variant="outline" onClick={() => choose(undefined)}>
                  {t("planning.clearFilters")}
                </Button>
              )
            }
          />
        )}
        <DayGroups items={entries} time={(entry) => entry.event.created_at}>
          {(entry) => (
            <li key={entry.event.id}>
              <EntryRow
                entry={entry}
                actor={findUser(entry.event.actor_id)}
                text={describe(entry.event)}
              />
            </li>
          )}
        </DayGroups>
        {activity.hasNextPage && (
          <div className="flex justify-center p-3">
            <Button
              variant="outline"
              pending={activity.isFetchingNextPage}
              onClick={() => void activity.fetchNextPage()}
            >
              {t("planning.inbox.more")}
            </Button>
          </div>
        )}
      </ScrollArea>
    </>
  );
}
