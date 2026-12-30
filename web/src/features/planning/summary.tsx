import { Link, useSearch } from "@tanstack/react-router";
import { History, Zap } from "lucide-react";
import type { ReactNode } from "react";
import { type ReportPeriod, useReport } from "@/api/activity";
import { useFindUser } from "@/api/members";
import { useProjects } from "@/api/projects";
import type { Project, ReportGroup, ReportItem, ReportProject } from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { GroupHeader } from "@/components/layout";
import { RelativeTime } from "@/components/relative-time";
import { PanelLink } from "@/features/issues";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { creditName } from "@/lib/credit";
import { formatDateTime, formatNumber } from "@/lib/format";
import { personName } from "@/lib/person";
import { cn } from "@/lib/utils";
import { SummarySkeleton, summaryRowClass } from "./skeletons";

/** What waits for somebody comes first. */
const groups: ReportGroup[] = ["review", "stuck", "finished", "new"];

const lineClass = "flex min-h-9 items-center gap-2 border-b px-(--gutter)";

/** What happened in the workspace while the person was away, by project. */
export function Summary({
  period,
  projectId,
  personId,
  clear,
}: {
  period: ReportPeriod;
  projectId?: string;
  personId?: string;
  /** Offered where nothing is found. */
  clear?: ReactNode;
}) {
  const workspace = useWorkspace();
  const projects = useProjects(workspace.id);
  const report = useReport(workspace.id, period, { project_id: projectId, person_id: personId });
  const { data } = report;

  if (report.isError && !data) {
    return <ErrorState error={report.error} onRetry={() => void report.refetch()} />;
  }
  if (!data || projects.isPending) return <SummarySkeleton />;
  if (data.projects.length === 0) {
    return (
      <EmptyState
        icon={History}
        title={t("planning.report.empty", { time: formatDateTime(data.since) })}
        action={clear}
      />
    );
  }
  return data.projects.map((part) => {
    const project = projects.data?.find(({ id }) => id === part.project_id);
    if (!project) return null;
    return (
      <section key={part.project_id} aria-label={project.name}>
        <GroupHeader title={project.name} />
        {part.released.length > 0 && <Released project={project} releases={part.released} />}
        {groups.map(
          (name) =>
            part.counts[name] > 0 && (
              <Group
                key={name}
                name={name}
                project={project}
                items={part.groups[name]}
                count={part.counts[name]}
                personId={personId}
              />
            ),
        )}
      </section>
    );
  });
}

function Released({
  project,
  releases,
}: {
  project: Project;
  releases: ReportProject["released"];
}) {
  const { slug } = useWorkspace();
  return (
    <p className={cn(lineClass, "flex-wrap gap-x-3 py-2")}>
      <span className="text-muted-foreground">{t("planning.release.released")}</span>
      {releases.map(({ id, name }) => (
        <Link
          key={id}
          to="/w/$slug/p/$projectKey/releases/$releaseId"
          params={{ slug, projectKey: project.key, releaseId: id }}
          className="max-w-full truncate rounded-sm hover:underline"
        >
          {name}
        </Link>
      ))}
    </p>
  );
}

function Group({
  name,
  project,
  items,
  count,
  personId,
}: {
  name: ReportGroup;
  project: Project;
  items: ReportItem[];
  count: number;
  personId: string | undefined;
}) {
  const { slug } = useWorkspace();
  return (
    <section>
      <h3 className={cn(lineClass, "text-muted-foreground")}>
        {t(`planning.report.${name}`)}
        <span className="text-xs tabular-nums">{formatNumber(count)}</span>
      </h3>
      <ul className="divide-y border-b empty:hidden">
        {items.map((item) => (
          <Row key={item.id} group={name} item={item} />
        ))}
      </ul>
      {count > items.length && (
        <div className={lineClass}>
          <Link
            to="/w/$slug/p/$projectKey/list"
            params={{ slug, projectKey: project.key }}
            search={{ filters: listFilters(name, project, personId) }}
            className="rounded-sm text-muted-foreground hover:text-foreground hover:underline @xl:ml-18"
          >
            {t("planning.report.more", { count: count - items.length })}
          </Link>
        </div>
      )}
    </section>
  );
}

/** The filters of a list that has the group in it. No list knows when something happened. */
function listFilters(name: ReportGroup, project: Project, personId: string | undefined): string {
  const waiting = project.statuses.filter((status) => status.waits_for_person);
  const filters: Record<string, string> = {
    review: { status_id: waiting.map(({ id }) => id).join() },
    stuck: { agent_state: "needs_approval,waiting,not_started,quiet,stopped" },
    finished: { category: "done" },
    new: { category: "!done" },
  }[name];
  return new URLSearchParams({
    ...filters,
    ...(personId && { assignee_id: personId }),
  }).toString();
}

/** Whose words stand there. Without an account they must not look like those of Kura. */
function saidBy(
  comment: NonNullable<ReportItem["comment"]>,
  findUser: ReturnType<typeof useFindUser>,
) {
  if (comment.automation) {
    return t("planning.activity.automation", { name: comment.automation });
  }
  if (comment.author_id) {
    const found = findUser(comment.author_id);
    return found ? personName(found) : undefined;
  }
  return comment.github ? "GitHub" : creditName(undefined, comment.imported_name);
}

function Row({ group, item }: { group: ReportGroup; item: ReportItem }) {
  const workspace = useWorkspace();
  const findUser = useFindUser(workspace.id);
  const { issue: openRef } = useSearch({ strict: false });
  const open = openRef === item.key || openRef === item.id;
  const { comment } = item;
  const author = comment ? saidBy(comment, findUser) : undefined;
  const stuck = group === "stuck";
  const byUser = findUser(item.by);
  const about = stuck ? reason(item, findUser) : byUser ? personName(byUser) : undefined;
  // In one line with a comment of the same person the name would stand there twice.
  const twice = !stuck && comment?.text && author === about;
  const aboutClass = cn("text-xs", stuck ? "text-destructive" : "text-muted-foreground");

  return (
    <li
      className={cn(
        summaryRowClass,
        "hover:bg-muted/60 keyboard:has-[a:focus-visible]:ring-2 keyboard:has-[a:focus-visible]:ring-ring keyboard:has-[a:focus-visible]:ring-inset",
        open && "bg-muted",
      )}
    >
      <span className="min-w-16 shrink-0 text-muted-foreground text-xs tabular-nums @max-xl:hidden">
        {item.key}
      </span>
      <div className="min-w-0 flex-1">
        <PanelLink
          issueKey={item.key}
          data-issue={item.id}
          aria-current={open || undefined}
          // The link covers the whole row.
          className="block truncate outline-none after:absolute after:inset-0 focus-visible:ring-0"
        >
          {item.title}
        </PanelLink>
        {/* Where there is little room this line has the key and who it is about too. */}
        <p className="flex min-w-0 gap-2 text-muted-foreground text-xs empty:hidden">
          <span className="shrink-0 tabular-nums @xl:hidden">{item.key}</span>
          {about && !twice && (
            <span
              className={cn(
                aboutClass,
                "min-w-0 @4xl:hidden",
                // Why something is stuck stands at the end of the sentence, so nothing is cut off.
                stuck ? "wrap-anywhere" : "truncate",
                comment?.text && "shrink-0 max-w-1/2",
              )}
            >
              {about}
            </span>
          )}
          {comment?.text && (
            <span className="truncate">
              {comment.automation && (
                <Zap aria-hidden="true" className="mr-1 inline size-3 shrink-0 align-[-2px]" />
              )}
              {author
                ? t("planning.report.said", { name: author, text: comment.text })
                : comment.text}
            </span>
          )}
        </p>
      </div>
      <span
        className={cn(
          aboutClass,
          "shrink-0 @max-4xl:hidden",
          stuck ? "w-1/3 wrap-anywhere" : "w-44 truncate",
        )}
      >
        {about}
      </span>
      <RelativeTime
        short
        value={item.at}
        className="w-20 shrink-0 text-right text-muted-foreground text-xs tabular-nums @max-xl:w-auto"
      />
    </li>
  );
}

/** Why the agent of an issue cannot go on. */
function reason(item: ReportItem, findUser: ReturnType<typeof useFindUser>): string {
  const assignee = findUser(item.assignee_id);
  const name = assignee ? personName(assignee) : t("common.agent");
  const byUser = findUser(item.by);
  const by = byUser ? personName(byUser) : undefined;
  switch (item.reason) {
    case "question":
      return t("issues.needs.question", { name: by ?? name });
    case "plan":
      return t("planning.activity.planned", { actor: by ?? name });
    case "approval":
      return t("issues.needs.approval", { name });
    case "not_started":
      return t("issues.needs.not_started", { name });
    case "quiet":
      return t("planning.activity.quiet", { name });
    case "stopped":
      return by ? t("planning.report.stopped", { name: by }) : t("planning.report.isStopped");
  }
  return "";
}
