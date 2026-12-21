import { memo } from "react";
import type { IssueUpdate } from "@/api/issues";
import type { Issue } from "@/api/types";
import { IconButton } from "@/components/icon-button";
import { IssueTypeIcon, PriorityIcon } from "@/components/issue-icons";
import { LabelBadge } from "@/components/label-badge";
import { Checkbox } from "@/components/ui/checkbox";
import { UserAvatar } from "@/components/user-avatar";
import { UserPicker } from "@/components/user-picker";
import { ChecklistCount, PullRequestMark } from "@/features/issue-extras";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { type DragLink, useIssueDrag } from "./drag";
import { assigneeName } from "./issue-row";
import type { Lookup } from "./lookup";
import { AgentMark, BlockedMark, ChildProgress, Controls, DueMark, PanelLink } from "./marks";
import { TitleInput } from "./title-input";

interface IssueCardProps {
  issue: Issue;
  lookup: Lookup;
  selected: boolean;
  /** Marks the issue that is open beside the board. */
  open: boolean;
  editing: boolean;
  onEditDone: () => void;
  onSelect: (id: string, range: boolean) => void;
  onUpdate: (input: IssueUpdate) => void;
}

/** The usual height of a card in pixels, used until it is measured. */
export const cardHeight = 92;

export const IssueCard = memo(function IssueCard(props: IssueCardProps) {
  const { item, link, moving } = useIssueDrag(props.issue, props.lookup.canWrite(props.issue));
  return (
    <div {...item} className={cn(moving && "opacity-50")}>
      <CardFace {...props} link={link} />
    </div>
  );
});

export function CardFace({
  issue,
  lookup,
  selected,
  open,
  editing,
  onEditDone,
  onSelect,
  onUpdate,
  link,
}: IssueCardProps & { link?: DragLink }) {
  const type = lookup.type(issue);
  const labels = lookup.labels(issue);
  const editable = lookup.canWrite(issue);
  const assignee = lookup.user(issue.assignee_id);
  const hasMarks =
    issue.due_date !== null ||
    issue.child_count > 0 ||
    issue.checklist_total > 0 ||
    issue.pull_request_state !== null ||
    issue.agent_state !== null ||
    (issue.blocked && issue.resolved_at === null);

  return (
    <div
      data-issue-item=""
      className={cn(
        "group/card relative grid gap-1.5 rounded-lg border bg-card p-2.5 hover:border-foreground/20 active:bg-muted/60 has-[a[data-issue]:focus-visible]:ring-2 has-[a[data-issue]:focus-visible]:ring-ring",
        open && "border-foreground/30 bg-muted/60",
        selected && "border-primary bg-primary/10 hover:border-primary",
      )}
    >
      <div className="flex h-5 items-center gap-1.5">
        {type && <IssueTypeIcon type={type} />}
        <span className="truncate text-muted-foreground text-xs tabular-nums">{issue.key}</span>
        <span className="ml-auto flex items-center gap-1.5">
          <Controls>
            <Checkbox
              checked={selected}
              aria-label={t("issues.select", { key: issue.key })}
              className="opacity-0 focus-visible:opacity-100 group-hover/card:opacity-100 data-checked:opacity-100 pointer-coarse:opacity-100"
              onClick={(event) => {
                event.preventDefault();
                onSelect(issue.id, event.shiftKey);
              }}
            />
          </Controls>
          {issue.priority !== "none" && <PriorityIcon priority={issue.priority} />}
          <Controls>
            {editable ? (
              <UserPicker
                workspaceId={lookup.workspaceId}
                value={issue.assignee_id}
                onChange={(next) => onUpdate({ id: issue.id, assignee_id: next ?? "" })}
                label={t("issues.field.assignee")}
                trigger={
                  <IconButton
                    size="icon-xs"
                    label={`${t("issues.field.assignee")}: ${assigneeName(issue, lookup)}`}
                  >
                    <UserAvatar user={assignee} size="sm" decorative />
                  </IconButton>
                }
              />
            ) : (
              <UserAvatar user={assignee} size="sm" />
            )}
          </Controls>
        </span>
      </div>
      {editing ? (
        <TitleInput issue={issue} onUpdate={onUpdate} onDone={onEditDone} className="h-7" />
      ) : (
        <PanelLink
          issueKey={issue.key}
          data-issue={issue.id}
          aria-current={open || undefined}
          // The link covers the whole card, below the buttons.
          className="line-clamp-3 select-none break-words outline-none after:absolute after:inset-0 focus-visible:ring-0"
          {...link}
        >
          {issue.title}
        </PanelLink>
      )}
      {labels.length > 0 && (
        <div className="flex flex-wrap gap-1">
          {labels.map((label) => (
            <LabelBadge key={label.id} label={label} />
          ))}
        </div>
      )}
      {hasMarks && (
        <div className="flex flex-wrap items-center gap-x-3">
          <BlockedMark issue={issue} />
          <AgentMark state={issue.agent_state} />
          <DueMark issue={issue} lookup={lookup} />
          <PullRequestMark issue={issue} />
          <ChecklistCount issue={issue} />
          <ChildProgress issue={issue} />
        </div>
      )}
    </div>
  );
}
