import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { FileText, History, SquareCheck } from "lucide-react";
import { useActivity } from "@/api/activity";
import { useFindUser } from "@/api/members";
import { useProjects } from "@/api/projects";
import type { ActivityEntry, Person } from "@/api/types";
import { Choice } from "@/components/choice";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { RelativeTime } from "@/components/relative-time";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { openIssue } from "@/features/issues";
import { TopBar, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { useActivityText } from "../activity-text";
import { DayGroups } from "../day-groups";

const rowClass =
  "flex w-full min-w-0 items-center gap-3 rounded-none px-4 py-2 text-left outline-none hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset active:bg-muted";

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
      <div className="flex items-center gap-2 border-b px-4 py-2">
        <Choice
          label={t("planning.project")}
          value={chosen ?? "all"}
          onChange={(value) => choose(value === "all" ? undefined : value)}
          options={[
            { value: "all", label: t("planning.search.allProjects") },
            ...(projects.data ?? []).map((item) => ({ value: item.id, label: item.name })),
          ]}
        />
      </div>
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
    </>
  );
}

function EntryRow({
  entry,
  actor,
  text,
}: {
  entry: ActivityEntry;
  actor: Person | undefined;
  text: string;
}) {
  const { event } = entry;
  const Icon = event.page_id ? FileText : SquareCheck;
  const content = (
    <>
      <UserAvatar user={actor} size="sm" decorative />
      <span className="min-w-0 flex-1">
        <span className="block truncate">{text}</span>
        <span className="flex min-w-0 items-center gap-1.5 text-muted-foreground text-xs">
          <Icon aria-hidden="true" className="size-3.5 shrink-0" />
          {entry.key && <span className="shrink-0 tabular-nums">{entry.key}</span>}
          <span className="truncate">{entry.title}</span>
        </span>
      </span>
      <RelativeTime
        value={event.created_at}
        className="shrink-0 text-muted-foreground text-xs tabular-nums"
      />
    </>
  );
  if (event.page_id) {
    return (
      <Link to="/p/$id" params={{ id: event.page_id }} className={rowClass}>
        {content}
      </Link>
    );
  }
  return (
    <button
      type="button"
      onClick={() => event.issue_id && openIssue(event.issue_id)}
      className={rowClass}
    >
      {content}
    </button>
  );
}
