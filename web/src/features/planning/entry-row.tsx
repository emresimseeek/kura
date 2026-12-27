import { Link } from "@tanstack/react-router";
import { FileText, SquareCheck, Tag } from "lucide-react";
import type { ActivityEntry, Person } from "@/api/types";
import { innerRowClass, rowClass } from "@/components/layout";
import { RelativeTime } from "@/components/relative-time";
import { UserAvatar } from "@/components/user-avatar";
import { openIssue } from "@/features/issues";
import { cn } from "@/lib/utils";

/** One thing that happened, which opens the issue or page. */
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
  const { event } = entry;
  const className = cn(inner ? innerRowClass : rowClass, "py-2");
  const isReleaseTag =
    !event.page_id &&
    !event.issue_id &&
    (event.kind === "release.tagged" || event.kind.startsWith("release.tag_"));
  const Icon = event.page_id ? FileText : isReleaseTag ? Tag : SquareCheck;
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
