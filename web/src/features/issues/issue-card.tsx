import { memo } from "react";
import type { IssueUpdate } from "@/api/issues";
import type { Issue } from "@/api/types";
import { IconButton } from "@/components/icon-button";
import { IssueTypeIcon, PriorityIcon } from "@/components/issue-icons";
import { LabelBadge } from "@/components/label-badge";
import { Checkbox } from "@/components/ui/checkbox";
import { UserAvatar } from "@/components/user-avatar";
import { UserPicker } from "@/components/user-picker";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { type DragLink, useIssueDrag } from "./drag";
import { assigneeName } from "./issue-row";
import type { Lookup } from "./lookup";
import { Controls, DueMark, FieldMarks, PanelLink } from "./marks";
import type { ShownFields } from "./shown-fields";
import { TitleInput } from "./title-input";

interface IssueCardProps {
  issue: Issue;
  lookup: Lookup;
  shown: ShownFields;
  selected: boolean;
  /** Marks the issue that is open beside the board. */
  open: boolean;
  editing: boolean;
  onEditDone: () => void;
  onSelect: (id: string, range: boolean) => void;
  onUpdate: (input: IssueUpdate) => void;
}

/** The usual height of a card in pixels, used until it is measured. */
export const cardHeight = 98;

export const IssueCard = memo(function IssueCard(props: IssueCardProps) {
  const { item, link, moving } = useIssueDrag(props.issue, props.lookup.canWrite(props.issue));
  return (
    <div {...item} className={cn(moving && "opacity-50")}>
      <CardFace {...props} link={link} />
    </div>
  );
});

export const CardFace = memo(function CardFace({
  issue,
  lookup,
  shown,
  selected,
  open,
  editing,
  onEditDone,
  onSelect,
  onUpdate,
  link,
}: IssueCardProps & { link?: DragLink }) {
  const type = lookup.type(issue);
  const labels = shown.has("labels") ? lookup.labels(issue) : [];
  const editable = lookup.canWrite(issue);
  const assignee = lookup.user(issue.assignee_id);

  return (
    <div
      data-issue-item=""
      className={cn(
        "group/card relative grid gap-2 rounded-lg border bg-card p-3 hover:border-foreground/20 active:bg-muted/60 has-[a[data-issue]:focus-visible]:ring-2 has-[a[data-issue]:focus-visible]:ring-ring",
        open && "border-foreground/30 bg-muted/60",
        selected && "border-primary bg-primary/10 hover:border-primary",
      )}
    >
      <div className="flex h-5 items-center gap-2">
        {type && shown.has("type") && <IssueTypeIcon type={type} />}
        {shown.has("key") && (
          <span className="truncate text-muted-foreground text-xs tabular-nums">{issue.key}</span>
        )}
        <span className="ml-auto flex items-center gap-2">
          {link && (
            // Not on the card that follows the pointer.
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
          )}
          {shown.has("priority") && issue.priority !== "none" && (
            <PriorityIcon priority={issue.priority} />
          )}
          {shown.has("assignee") && (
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
                      edge="end"
                      label={`${t("issues.field.assignee")}: ${assigneeName(issue, lookup)}`}
                      shortcut="assignee"
                    >
                      <UserAvatar user={assignee} size="sm" decorative />
                    </IconButton>
                  }
                />
              ) : (
                <UserAvatar user={assignee} size="sm" />
              )}
            </Controls>
          )}
        </span>
      </div>
      {editing ? (
        <TitleInput issue={issue} onDone={onEditDone} className="h-7" />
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
      <div className="flex min-w-0 flex-wrap items-center gap-x-3 empty:hidden">
        {shown.has("due") && <DueMark issue={issue} lookup={lookup} />}
        <FieldMarks issue={issue} lookup={lookup} shown={shown} />
      </div>
    </div>
  );
});
