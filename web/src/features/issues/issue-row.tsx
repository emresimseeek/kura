import { CalendarPlus, Tag } from "lucide-react";
import { type ComponentProps, memo } from "react";
import type { IssueUpdate } from "@/api/issues";
import type { Issue } from "@/api/types";
import { DatePicker } from "@/components/date-picker";
import { IconButton } from "@/components/icon-button";
import { IssueTypeIcon, PriorityIcon, StatusIcon } from "@/components/issue-icons";
import { LabelBadge } from "@/components/label-badge";
import { Checkbox } from "@/components/ui/checkbox";
import { UserAvatar } from "@/components/user-avatar";
import { UserPicker } from "@/components/user-picker";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { type DragLink, useIssueDrag } from "./drag";
import type { Lookup } from "./lookup";
import { Controls, FieldMarks, PanelLink } from "./marks";
import { LabelPicker, PriorityPicker, StatusPicker } from "./property-pickers";
import type { ShownFields } from "./shown-fields";
import { TitleInput } from "./title-input";

interface IssueRowProps {
  issue: Issue;
  lookup: Lookup;
  shown: ShownFields;
  selected: boolean;
  /** Marks the issue that is open beside the list. */
  open: boolean;
  editing: boolean;
  onEditDone: () => void;
  onSelect: (id: string, range: boolean) => void;
  onUpdate: (input: IssueUpdate) => void;
  /** From useIssueDrag, when the row can be dragged. */
  link?: DragLink;
}

/** The height of a row in pixels. */
export const rowHeight = 36;

/** One issue in a list. Status, priority, labels, due date and assignee change in place. */
export const IssueRow = memo(function IssueRow({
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
}: IssueRowProps) {
  const project = lookup.project(issue);
  const status = lookup.status(issue);
  const type = lookup.type(issue);
  const labels = lookup.labels(issue);
  const assignee = lookup.user(issue.assignee_id);
  const editable = lookup.canWrite(issue);
  const priority = t(`common.priority.${issue.priority}`);
  const overdue = lookup.isOverdue(issue);

  return (
    <div
      data-issue-item=""
      className={cn(
        "group/row relative flex h-9 items-center gap-2 border-b px-3 hover:bg-muted/60 has-[a[data-issue]:focus-visible]:ring-2 has-[a[data-issue]:focus-visible]:ring-ring has-[a[data-issue]:focus-visible]:ring-inset",
        open && "bg-muted",
        selected && "bg-primary/10 hover:bg-primary/15",
      )}
    >
      <Controls>
        <Checkbox
          checked={selected}
          aria-label={t("issues.select", { key: issue.key })}
          className="opacity-0 focus-visible:opacity-100 group-hover/row:opacity-100 data-checked:opacity-100 pointer-coarse:opacity-100"
          onClick={(event) => {
            event.preventDefault();
            onSelect(issue.id, event.shiftKey);
          }}
        />
      </Controls>
      {shown.has("priority") && (
        <Controls>
          {editable ? (
            <PriorityPicker
              value={issue.priority}
              onChange={(next) => onUpdate({ id: issue.id, priority: next })}
              trigger={
                <IconButton size="icon-xs" label={`${t("issues.field.priority")}: ${priority}`}>
                  <PriorityIcon priority={issue.priority} decorative className="size-4" />
                </IconButton>
              }
            />
          ) : (
            <PriorityIcon priority={issue.priority} />
          )}
        </Controls>
      )}
      {shown.has("key") && (
        <span className="w-16 shrink-0 truncate text-muted-foreground text-xs tabular-nums max-sm:hidden">
          {issue.key}
        </span>
      )}
      {shown.has("status") && (
        <Controls>
          {status && project && editable ? (
            <StatusPicker
              project={project}
              value={issue.status_id}
              onChange={(next) => onUpdate({ id: issue.id, status_id: next })}
              trigger={
                <IconButton size="icon-xs" label={`${t("issues.field.status")}: ${status.name}`}>
                  <StatusIcon status={status} decorative className="size-4" />
                </IconButton>
              }
            />
          ) : (
            status && <StatusIcon status={status} />
          )}
        </Controls>
      )}
      {type && shown.has("type") && <IssueTypeIcon type={type} className="max-sm:hidden" />}
      {editing ? (
        <TitleInput issue={issue} onDone={onEditDone} className="h-7 min-w-0 flex-1" />
      ) : (
        <PanelLink
          issueKey={issue.key}
          data-issue={issue.id}
          aria-current={open || undefined}
          // The link covers the whole row, below the buttons.
          className="min-w-32 flex-1 select-none truncate outline-none after:absolute after:inset-0 focus-visible:ring-0"
          {...link}
        >
          {issue.title}
        </PanelLink>
      )}
      <span className="ml-auto flex min-w-0 max-w-1/2 items-center gap-3 overflow-hidden max-md:hidden">
        <FieldMarks issue={issue} lookup={lookup} shown={shown} />
      </span>
      {shown.has("labels") && (
        <Controls className="gap-1 max-lg:hidden">
          {labels.slice(0, 2).map((label) => (
            <LabelBadge key={label.id} label={label} className="max-w-28" />
          ))}
          {labels.length > 2 && (
            <span
              className="text-muted-foreground text-xs tabular-nums"
              title={labels.map((label) => label.name).join(", ")}
            >
              +{labels.length - 2}
            </span>
          )}
          {editable && (
            <LabelPicker
              value={issue.label_ids}
              onChange={(next) => onUpdate({ id: issue.id, label_ids: next })}
              trigger={
                <IconButton
                  size="icon-xs"
                  label={t("issues.field.labels")}
                  className="text-muted-foreground opacity-0 focus-visible:opacity-100 group-hover/row:opacity-100 aria-expanded:opacity-100"
                >
                  <Tag aria-hidden="true" />
                </IconButton>
              }
            />
          )}
        </Controls>
      )}
      {shown.has("due") && (
        <Controls className="w-20 justify-end max-sm:hidden">
          {editable ? (
            <DatePicker
              label={t("issues.field.due")}
              value={issue.due_date}
              onChange={(next) => onUpdate({ id: issue.id, due_date: next ?? "" })}
              trigger={<DueButton day={issue.due_date} overdue={overdue} />}
            />
          ) : (
            issue.due_date && (
              <span className={cn("text-xs tabular-nums", overdue && "text-destructive")}>
                {formatDay(issue.due_date)}
              </span>
            )
          )}
        </Controls>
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
      )}
    </div>
  );
});

export function assigneeName(issue: Issue, lookup: Lookup): string {
  if (!issue.assignee_id) return t("common.userPicker.unassigned");
  return lookup.user(issue.assignee_id)?.name ?? t("common.unknownUser");
}

function DueButton({
  day,
  overdue,
  ...props
}: { day: string | null; overdue: boolean } & Omit<
  ComponentProps<typeof IconButton>,
  "label" | "children"
>) {
  const label = t("issues.field.due");
  if (!day) {
    return (
      <IconButton
        {...props}
        size="icon-xs"
        label={label}
        className="text-muted-foreground opacity-0 focus-visible:opacity-100 group-hover/row:opacity-100 aria-expanded:opacity-100"
      >
        <CalendarPlus aria-hidden="true" />
      </IconButton>
    );
  }
  const text = formatDay(day);
  return (
    <IconButton
      {...props}
      size="xs"
      label={`${label}: ${text}${overdue ? `, ${t("issues.mark.overdue")}` : ""}`}
      className={cn("tabular-nums", overdue ? "text-destructive" : "text-muted-foreground")}
    >
      {text}
    </IconButton>
  );
}

/** A row of the backlog, which can also be dragged. */
export const DraggableRow = memo(function DraggableRow(props: IssueRowProps) {
  const { item, link, moving } = useIssueDrag(props.issue, props.lookup.canWrite(props.issue));
  return (
    <div {...item} className={cn(moving && "opacity-50")}>
      <IssueRow {...props} link={link} />
    </div>
  );
});
