import { Link } from "@tanstack/react-router";
import { FileText, SquareCheck, Tag, Zap } from "lucide-react";
import { useProjects } from "@/api/projects";
import type { ActivityEntry, Person } from "@/api/types";
import { innerRowClass, rowClass } from "@/components/layout";
import { RelativeTime } from "@/components/relative-time";
import { UserAvatar } from "@/components/user-avatar";
import { openIssue } from "@/features/issues";
import { useWorkspace } from "@/features/shell";
import { cn } from "@/lib/utils";

/** One thing that happened, which opens the issue, page, or automation settings. */
export function EntryRow({
  entry,
  actor,
  text,
  inner,
}: {
  entry: ActivityEntry;
  actor: Person | undefined;
  text: string;
  /** In a section, whose edges it shares. Otherwise it is as wide as the screen. */
  inner?: boolean;
}) {
  const workspace = useWorkspace();
  const projects = useProjects(workspace.id, { archived: true }).data;
  const { event } = entry;
  const className = cn(inner ? innerRowClass : rowClass, "py-2");
  const isReleaseTag =
    !event.page_id &&
    !event.issue_id &&
    (event.kind === "release.tagged" || event.kind.startsWith("release.tag_"));
  const isAutomation = Boolean(event.automation) || event.kind.startsWith("automation.");
  const automationProject =
    !event.page_id && !event.issue_id && event.kind.startsWith("automation.") && event.project_id
      ? projects?.find((project) => project.id === event.project_id)
      : undefined;
  const Icon = event.page_id ? FileText : isReleaseTag ? Tag : isAutomation ? Zap : SquareCheck;
  const content = (
    <>
      {isAutomation ? (
        <span
          aria-hidden="true"
          className="flex size-5 shrink-0 items-center justify-center rounded-full border text-muted-foreground"
        >
          <Zap className="size-[65%]" />
        </span>
      ) : (
        <UserAvatar user={actor} size="sm" decorative />
      )}
      <span className="min-w-0 flex-1">
        <span className="block truncate">{text}</span>
        <span className="flex min-w-0 items-center gap-1.5 text-muted-foreground text-xs">
          <Icon aria-hidden="true" className="size-3.5 shrink-0" />
          {entry.key && <span className="shrink-0 tabular-nums">{entry.key}</span>}
          <span className="truncate">{entry.title}</span>
        </span>
      </span>
      <RelativeTime
        short
        value={event.created_at}
        className="shrink-0 text-muted-foreground text-xs tabular-nums"
      />
    </>
  );
  if (event.page_id) {
    return (
      <Link to="/p/$id" params={{ id: event.page_id }} className={className}>
        {content}
      </Link>
    );
  }
  if (automationProject) {
    return (
      <Link
        to="/settings/w/$slug/p/$projectKey/automations"
        params={{ slug: workspace.slug, projectKey: automationProject.key }}
        className={className}
      >
        {content}
      </Link>
    );
  }
  if (!event.issue_id) {
    return <div className={className}>{content}</div>;
  }
  return (
    <button
      type="button"
      onClick={() => event.issue_id && openIssue(event.issue_id)}
      className={className}
    >
      {content}
    </button>
  );
}
