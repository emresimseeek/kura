import { Link } from "@tanstack/react-router";
import { FolderKanban, Plus } from "lucide-react";
import { type ReactNode, useMemo, useState } from "react";
import { useHome, useUnreadHere } from "@/api/home";
import { useFindUser, useWorkspaceAccess } from "@/api/members";
import { useProjects } from "@/api/projects";
import type { Issue } from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { PriorityIcon, StatusIcon } from "@/components/issue-icons";
import { innerRowClass, ScrollArea, Section } from "@/components/layout";
import { RelativeTime } from "@/components/relative-time";
import { Button } from "@/components/ui/button";
import { type Lookup, PanelLink, useLookup, useProjectDetails } from "@/features/issues";
import { CreateProjectDialog, TopBar, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { personName } from "@/lib/person";
import { cn } from "@/lib/utils";
import { useActivityText } from "../activity-text";
import { EntryRow } from "../entry-row";
import { noticeText, noticeTime, notificationText, notificationTitle } from "../notification-text";
import {
  HomeEntriesSkeleton,
  HomeIssuesSkeleton,
  homeClass,
  homeColumnClass,
  homeLinkClass,
} from "../skeletons";
import { useOpenNotification } from "../use-open-notification";

/** As many rows as there are unread ones beside it. The full page has the rest. */
const activityShown = 5;

/** /w/$slug: where a workspace starts. */
export default function HomeRoute() {
  const workspace = useWorkspace();
  const access = useWorkspaceAccess(workspace);
  const projects = useProjects(workspace.id);
  const home = useHome(workspace.id);
  const [creating, setCreating] = useState(false);
  const noProjects = projects.data?.length === 0;
  const failed = home.isError ? home : projects.isError ? projects : null;

  return (
    <>
      <TopBar title={t("common.nav.home")} />
      <ScrollArea>
        {failed && <ErrorState error={failed.error} onRetry={() => void failed.refetch()} />}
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
        {!failed && !noProjects && <Overview data={projects.data && home.data} />}
      </ScrollArea>
      <CreateProjectDialog open={creating} onOpenChange={setCreating} />
    </>
  );
}

/** What is due, then what comes after, then the news. Without data every part shows that it loads. */
function Overview({ data }: { data: ReturnType<typeof useHome>["data"] }) {
  const workspace = useWorkspace();
  const params = { slug: workspace.slug };
  const projectIds = useMemo(
    () => [...(data?.next ?? []), ...(data?.this_week ?? [])].map((issue) => issue.project_id),
    [data],
  );
  const lookup = useLookup(workspace.id, useProjectDetails(projectIds));
  const unread = useUnreadHere(workspace.id);
  const open = useOpenNotification();
  const findUser = useFindUser(workspace.id);
  const describe = useActivityText(workspace.id);

  return (
    <div className={homeClass}>
      <div data-edges="" className={homeColumnClass}>
        <Section
          title={t("planning.home.week")}
          detail={data && `${formatDay(data.week_from)} – ${formatDay(data.week_to)}`}
        >
          <IssueRows issues={data?.this_week} lookup={lookup} empty={t("planning.home.noWeek")} />
        </Section>
        <Section
          title={t("planning.home.next")}
          actions={
            <Link to="/w/$slug/my-issues" params={params} className={homeLinkClass}>
              {t("common.nav.myIssues")}
            </Link>
          }
        >
          <IssueRows issues={data?.next} lookup={lookup} empty={t("planning.home.noNext")} />
        </Section>
      </div>
      <div data-edges="" className={homeColumnClass}>
        <Section
          title={t("planning.home.unread")}
          actions={
            <Link to="/w/$slug/inbox" params={params} className={homeLinkClass}>
              {t("common.nav.inbox")}
            </Link>
          }
        >
          {unread.isError ? (
            <ErrorState error={unread.error} onRetry={() => void unread.refetch()} />
          ) : (
            <Rows
              items={unread.data?.items}
              rowKey={(item) => item.id}
              empty={t("planning.home.noUnread")}
            >
              {(item) => (
                <button
                  type="button"
                  onClick={() => open(item)}
                  className={cn(innerRowClass, "py-2")}
                >
                  <span className="min-w-0 flex-1">
                    <span className="block truncate">{notificationTitle(item)}</span>
                    <span className="block truncate text-muted-foreground text-xs tabular-nums">
                      {[
                        item.key,
                        item.details
                          ? noticeText(item.details, item.event.kind)
                          : item.event.kind === "automation.stopped" ||
                              item.event.kind === "automation.notice"
                            ? notificationText(item)
                            : [item.actor && personName(item.actor), notificationText(item)]
                                .filter(Boolean)
                                .join(" "),
                      ]
                        .filter(Boolean)
                        .join(" · ")}
                    </span>
                  </span>
                  <RelativeTime
                    short
                    value={noticeTime(item)}
                    className="shrink-0 text-muted-foreground text-xs tabular-nums"
                  />
                </button>
              )}
            </Rows>
          )}
        </Section>
        <Section
          title={t("planning.home.activity")}
          actions={
            <Link to="/w/$slug/activity" params={params} className={homeLinkClass}>
              {t("common.nav.activity")}
            </Link>
          }
        >
          <Rows
            items={data?.activity.slice(0, activityShown)}
            rowKey={(entry) => entry.event.id}
            empty={t("planning.activity.emptyDescription")}
          >
            {(entry) => (
              <EntryRow
                inner
                entry={entry}
                actor={findUser(entry.event.actor_id)}
                text={describe(entry)}
              />
            )}
          </Rows>
        </Section>
      </div>
    </div>
  );
}

/** The rows of one part, how it loads, or that it has none. */
function Rows<Item>({
  items,
  rowKey,
  empty,
  waiting = <HomeEntriesSkeleton />,
  children,
}: {
  items: Item[] | undefined;
  rowKey: (item: Item) => string;
  empty: string;
  /** Stands until the items are there. */
  waiting?: ReactNode;
  children: (item: Item) => ReactNode;
}) {
  if (!items) return waiting;
  if (items.length === 0) return <p className="text-muted-foreground">{empty}</p>;
  return (
    <ul className="divide-y border-b">
      {items.map((item) => (
        <li key={rowKey(item)}>{children(item)}</li>
      ))}
    </ul>
  );
}

function IssueRows({
  issues,
  lookup,
  empty,
}: {
  issues: Issue[] | undefined;
  lookup: Lookup;
  empty: string;
}) {
  return (
    <Rows
      items={issues}
      rowKey={(issue) => issue.id}
      empty={empty}
      waiting={<HomeIssuesSkeleton />}
    >
      {(issue) => {
        const status = lookup.status(issue);
        const overdue = lookup.isOverdue(issue);
        return (
          <PanelLink issueKey={issue.key} className={innerRowClass}>
            <PriorityIcon priority={issue.priority} className="size-4" />
            {status ? <StatusIcon status={status} /> : <span className="size-4 shrink-0" />}
            <span className="min-w-16 shrink-0 text-muted-foreground text-xs tabular-nums @max-xl:hidden">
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
        );
      }}
    </Rows>
  );
}
