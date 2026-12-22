import { Link } from "@tanstack/react-router";
import { FileText, SquareCheck } from "lucide-react";
import type { ActivityEntry, Person } from "@/api/types";
import { RelativeTime } from "@/components/relative-time";
import { UserAvatar } from "@/components/user-avatar";
import { openIssue } from "@/features/issues";

const rowClass =
  "flex w-full min-w-0 items-center gap-3 rounded-none px-(--gutter) py-2 text-left outline-none hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset active:bg-muted";

/** One thing that happened, which opens the issue or page. */
export function EntryRow({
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
