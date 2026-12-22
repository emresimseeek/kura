import type { ReactNode } from "react";
import type { GitBoxIssue, GitComment } from "@/api/types";
import { Markdown } from "@/components/editor";
import { RelativeTime } from "@/components/relative-time";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

/** A fact that leads to GitHub, among facts that do not. */
export const outLinkClass =
  "rounded-sm underline decoration-border underline-offset-4 outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring";

/** The address of the issue at GitHub, such as "nova-works/rocket #12". */
export function IssueAddress({ issue }: { issue: Pick<GitBoxIssue, "repo" | "number" | "url"> }) {
  return (
    <a
      href={issue.url}
      target="_blank"
      rel="noopener noreferrer"
      className={cn(outLinkClass, "min-w-0 break-words tabular-nums")}
    >
      {`${issue.repo} #${issue.number}`}
    </a>
  );
}

/** Markdown by a stranger. Without a workspace no key in it turns into the title of an issue. */
export function OutsideText({ value }: { value: string }) {
  if (!value.trim()) return <p className="text-muted-foreground">{t("git.box.noText")}</p>;
  return <Markdown value={value} />;
}

/** A comment that nobody let in yet: who and when, then the text below. */
export function OutsideComment({
  comment,
  lead,
  children,
}: {
  comment: GitComment;
  /** Before the name, such as a box to tick. */
  lead?: ReactNode;
  /** What can be done with it, below the text. */
  children?: ReactNode;
}) {
  return (
    <li className="grid grid-cols-1 gap-1">
      <div className="flex min-h-6 items-center gap-2">
        {lead}
        <span className="truncate font-medium">{comment.author || t("common.unknownUser")}</span>
        {comment.bot && <span className="text-muted-foreground text-xs">{t("git.box.bot")}</span>}
        <a
          href={comment.url}
          target="_blank"
          rel="noopener noreferrer"
          className={cn(outLinkClass, "shrink-0 text-muted-foreground text-xs")}
        >
          <RelativeTime value={comment.created_at} />
        </a>
        {comment.comment_id !== null && (
          <span className="truncate text-muted-foreground text-xs">
            {t("git.issue.editedComment")}
          </span>
        )}
      </div>
      <div className={cn("min-w-0", lead && "pl-6")}>
        <OutsideText value={comment.body} />
        {children}
      </div>
    </li>
  );
}

/** Below the comments that wait, when a stranger wrote more than there is room for. */
export function MoreComments() {
  return <li className="text-muted-foreground">{t("git.box.moreComments")}</li>;
}

/** Above the buttons, when what is read is not what GitHub or the box has now. */
export function Notice({
  text,
  action,
  onAction,
}: {
  text: string;
  action: string;
  onAction: () => void;
}) {
  return (
    <div className="flex items-center justify-between gap-3">
      <p role="status" className="min-w-0">
        {text}
      </p>
      <Button type="button" variant="outline" size="sm" onClick={onAction}>
        {action}
      </Button>
    </div>
  );
}
