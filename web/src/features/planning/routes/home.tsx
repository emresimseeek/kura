import { Link } from "@tanstack/react-router";
import { FolderKanban, Plus } from "lucide-react";
import { type ReactNode, useId, useMemo, useState } from "react";
import { useHome, useUnreadHere } from "@/api/home";
import { useFindUser, useWorkspaceAccess } from "@/api/members";
import { useProjects } from "@/api/projects";
import type { Issue } from "@/api/types";
import { canWriteWorkspace } from "@/api/workspaces";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { PriorityIcon, StatusIcon } from "@/components/issue-icons";
import { RelativeTime } from "@/components/relative-time";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import {
  type Lookup,
  openNewIssue,
  PanelLink,
  useLookup,
  useProjectDetails,
} from "@/features/issues";
import { CreateProjectDialog, TopBar, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { useActivityText } from "../activity-text";
import { EntryRow } from "../entry-row";
import { notificationText } from "../notification-text";
import { useOpenNotification } from "../use-open-notification";

/** How many rows the two lists on the side show before their full page is needed. */
const unreadShown = 5;
const activityShown = 10;

const linkClass = "rounded-sm underline underline-offset-4";

/** /w/$slug: where a workspace starts. */
export default function HomeRoute() {
  const workspace = useWorkspace();
  const access = useWorkspaceAccess(workspace);
  const projects = useProjects(workspace.id);
  const home = useHome(workspace.id);
  const [creating, setCreating] = useState(false);
  const canWrite = canWriteWorkspace(workspace);
  const noProjects = projects.data?.length === 0;
  const failed = home.isError ? home : projects.isError ? projects : null;

  return (
    <>
      <TopBar
        title={t("common.nav.home")}
        actions={
          canWrite &&
          !noProjects && (
            <Button onClick={() => void openNewIssue({})}>
              <Plus aria-hidden="true" />
              {t("common.palette.newIssue")}
            </Button>
          )
        }
      />
      {failed && <ErrorState error={failed.error} onRetry={() => void failed.refetch()} />}
      {!failed && (home.isPending || projects.isPending) && <ListSkeleton />}
      {!failed && noProjects && (
        <EmptyState
          icon={FolderKanban}
          title={t("common.project.emptyTitle")}
          description={t(
            access.limited ? "common.project.emptyLimited" : "common.project.emptyDescription",
          )}
          action={
            access.writeShared && (
              <Button onClick={() => setCreating(true)}>
                <Plus aria-hidden="true" />
                {t("common.project.new")}
              </Button>
            )
          }
        />
      )}
      {!failed && !noProjects && projects.data && home.data && <Overview data={home.data} />}
      <CreateProjectDialog open={creating} onOpenChange={setCreating} />
    </>
  );
}

function Overview({ data }: { data: NonNullable<ReturnType<typeof useHome>["data"]> }) {
  const workspace = useWorkspace();
  const params = { slug: workspace.slug };
  const projectIds = useMemo(
    () => [...data.next, ...data.this_week].map((issue) => issue.project_id),
    [data],
  );
  const lookup = useLookup(workspace.id, useProjectDetails(projectIds));
  const unread = useUnreadHere(workspace.id, unreadShown);
  const open = useOpenNotification();
  const findUser = useFindUser(workspace.id);
  const describe = useActivityText(workspace.id);
  const myIssues = (
    <Link to="/w/$slug/my-issues" params={params} className={linkClass}>
      {t("common.nav.myIssues")}
    </Link>
  );

  return (
    <div className="grid items-start gap-x-8 gap-y-6 py-6 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
      <div className="grid min-w-0 gap-6">
        <Section title={t("planning.home.next")} aside={myIssues}>
          {data.next.length === 0 ? (
            <Nothing>{t("planning.home.noNext")}</Nothing>
          ) : (
            <IssueRows issues={data.next} lookup={lookup} />
          )}
        </Section>
        <Section
          title={t("planning.home.week")}
          aside={
            <span className="text-muted-foreground tabular-nums">
              {formatDay(data.week_from)} – {formatDay(data.week_to)}
            </span>
          }
        >
          {data.this_week.length === 0 ? (
            <Nothing>{t("planning.home.noWeek")}</Nothing>
          ) : (
            <IssueRows issues={data.this_week} lookup={lookup} />
          )}
        </Section>
      </div>
      <div className="grid min-w-0 gap-6">
        <Section
          title={t("planning.home.unread")}
          aside={
            <Link to="/w/$slug/inbox" params={params} className={linkClass}>
              {t("common.nav.inbox")}
            </Link>
          }
        >
          {unread.isError && (
            <ErrorState error={unread.error} onRetry={() => void unread.refetch()} />
          )}
          {unread.isPending && <ListSkeleton rows={2} />}
          {unread.data?.items.length === 0 && <Nothing>{t("planning.home.noUnread")}</Nothing>}
          <ul className="divide-y">
            {unread.data?.items.map((item) => (
              <li key={item.id}>
                <button
                  type="button"
                  onClick={() => open(item)}
                  className="flex w-full min-w-0 items-center gap-3 px-(--gutter) py-2 text-left outline-none hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset active:bg-muted"
                >
                  <span className="min-w-0 flex-1">
                    <span className="block truncate">
                      {item.key && (
                        <span className="mr-1.5 text-muted-foreground tabular-nums">
                          {item.key}
                        </span>
                      )}
                      {item.title}
                    </span>
                    <span className="block truncate text-muted-foreground text-xs">
                      {item.actor?.name ?? t("planning.inbox.system")} ·{" "}
                      {notificationText(item.event)}
                    </span>
                  </span>
                  <RelativeTime
                    value={item.created_at}
                    className="shrink-0 text-muted-foreground text-xs"
                  />
                </button>
              </li>
            ))}
          </ul>
        </Section>
        <Section
          title={t("planning.home.activity")}
          aside={
            <Link to="/w/$slug/activity" params={params} className={linkClass}>
              {t("common.nav.activity")}
            </Link>
          }
        >
          {data.activity.length === 0 && (
            <Nothing>{t("planning.activity.emptyDescription")}</Nothing>
          )}
          <ul className="divide-y">
            {data.activity.slice(0, activityShown).map((entry) => (
              <li key={entry.event.id}>
                <EntryRow
                  entry={entry}
                  actor={findUser(entry.event.actor_id)}
                  text={describe(entry.event)}
                />
              </li>
            ))}
          </ul>
        </Section>
      </div>
    </div>
  );
}

function Section({
  title,
  aside,
  children,
}: {
  title: string;
  aside: ReactNode;
  children: ReactNode;
}) {
  const id = useId();
  return (
    <section aria-labelledby={id} className="min-w-0">
      <div className="flex items-baseline justify-between gap-3 border-b px-(--gutter) pb-1">
        <h2 id={id} className="font-medium">
          {title}
        </h2>
        <span className="text-xs">{aside}</span>
      </div>
      {children}
    </section>
  );
}

function Nothing({ children }: { children: ReactNode }) {
  return <p className="px-(--gutter) py-2 text-muted-foreground">{children}</p>;
}

function IssueRows({ issues, lookup }: { issues: Issue[]; lookup: Lookup }) {
  return (
    <ul className="divide-y">
      {issues.map((issue) => {
        const status = lookup.status(issue);
        const overdue = lookup.isOverdue(issue);
        return (
          <li key={issue.id}>
            <PanelLink
              issueKey={issue.key}
              className="flex h-9 min-w-0 items-center gap-2 px-(--gutter) outline-none hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset active:bg-muted"
            >
              <PriorityIcon priority={issue.priority} className="size-4" />
              {status ? <StatusIcon status={status} /> : <span className="size-4 shrink-0" />}
              <span className="w-16 shrink-0 truncate text-muted-foreground text-xs tabular-nums max-sm:hidden">
                {issue.key}
              </span>
              <span className="min-w-0 flex-1 truncate">{issue.title}</span>
              {issue.due_date && (
                <span
                  className={cn(
                    "shrink-0 text-xs tabular-nums",
                    overdue ? "text-destructive" : "text-muted-foreground",
                  )}
                >
                  {overdue && <span className="sr-only">{t("issues.mark.overdue")} </span>}
                  {formatDay(issue.due_date)}
                </span>
              )}
            </PanelLink>
          </li>
        );
      })}
    </ul>
  );
}
