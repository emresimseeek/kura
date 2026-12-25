import { CalendarPlus, ChevronDown, ChevronRight, Tag } from "lucide-react";
import { type ComponentProps, memo } from "react";
import type { IssueUpdate } from "@/api/issues";
import type { Issue, Label } from "@/api/types";
import { DatePicker } from "@/components/date-picker";
import { IconButton } from "@/components/icon-button";
import { IssueTypeIcon, PriorityIcon, StatusIcon } from "@/components/issue-icons";
import { LabelBadge } from "@/components/label-badge";
import { Checkbox } from "@/components/ui/checkbox";
import { UserAvatar } from "@/components/user-avatar";
import { UserPicker } from "@/components/user-picker";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { personName } from "@/lib/person";
import { cn } from "@/lib/utils";
import { type DragLink, useIssueDrag } from "./drag";
import type { Lookup } from "./lookup";
import { Controls, FieldMarks, OwnerName, PanelLink } from "./marks";
import { issueRowClass, rowDueClass, rowKeyClass, rowLeadClass } from "./measures";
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
  /** Where the row stands in a list that nests subtasks. */
  level?: "plain" | "child" | "folded" | "unfolded";
  onFold?: (id: string) => void;
  /** Only there to hold its subtasks, so it is dimmed and cannot be selected or changed. */
  context?: boolean;
}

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
  level,
  onFold,
  context = false,
}: IssueRowProps) {
  const project = lookup.project(issue);
  const status = lookup.status(issue);
  const type = lookup.type(issue);
  const assignee = lookup.user(issue.assignee_id);
  const editable = !context && lookup.canWrite(issue);
  const priority = t(`common.priority.${issue.priority}`);
  const overdue = lookup.isOverdue(issue);

  return (
    <div
      data-issue-item={context ? undefined : ""}
      title={context ? t("issues.list.context") : undefined}
      className={cn(
        issueRowClass,
        "group/row relative hover:bg-muted/60 keyboard:has-[a[data-row-link]:focus-visible]:ring-2 keyboard:has-[a[data-row-link]:focus-visible]:ring-ring keyboard:has-[a[data-row-link]:focus-visible]:ring-inset",
        context && "text-muted-foreground",
        open && "bg-muted",
        selected && !context && "bg-primary/10 hover:bg-primary/15",
      )}
    >
      {/* Every icon has a column of 16 px. Its button is larger and reaches into the gaps. */}
      <div className={rowLeadClass}>
        <Controls>
          <Checkbox
            checked={selected}
            disabled={context}
            aria-label={t("issues.select", { key: issue.key })}
            onClick={(event) => {
              event.preventDefault();
              onSelect(issue.id, event.shiftKey);
            }}
          />
        </Controls>
        {shown.has("priority") && (
          <Controls className="w-4 justify-center">
            {editable ? (
              <PriorityPicker
                value={issue.priority}
                onChange={(next) => onUpdate({ id: issue.id, priority: next })}
                trigger={
                  <IconButton
                    size="icon-xs"
                    label={`${t("issues.field.priority")}: ${priority}`}
                    shortcut="priority"
                  >
                    <PriorityIcon priority={issue.priority} decorative className="size-4" />
                  </IconButton>
                }
              />
            ) : (
              <PriorityIcon priority={issue.priority} className="size-4" />
            )}
          </Controls>
        )}
        {shown.has("key") && (
          <span className={cn("text-muted-foreground text-xs tabular-nums", rowKeyClass)}>
            {issue.key}
          </span>
        )}
        {shown.has("status") && (
          <Controls className="w-4 justify-center">
            {status && project && editable ? (
              <StatusPicker
                project={project}
                value={issue.status_id}
                onChange={(next) => onUpdate({ id: issue.id, status_id: next })}
                trigger={
                  <IconButton
                    size="icon-xs"
                    label={`${t("issues.field.status")}: ${status.name}`}
                    shortcut="status"
                  >
                    <StatusIcon status={status} decorative className="size-4" />
                  </IconButton>
                }
              />
            ) : (
              status && <StatusIcon status={status} className="size-4" />
            )}
          </Controls>
        )}
        {level && (
          // Only the title of a subtask is indented, so that all other columns stay straight.
          <Controls className={level === "child" ? "w-10" : "w-4 justify-center"}>
            {(level === "folded" || level === "unfolded") && (
              <IconButton
                size="icon-xs"
                label={t(level === "folded" ? "issues.list.unfold" : "issues.list.fold", {
                  key: issue.key,
                })}
                aria-expanded={level === "unfolded"}
                className="text-muted-foreground"
                onClick={() => onFold?.(issue.id)}
              >
                {level === "folded" ? (
                  <ChevronRight aria-hidden="true" />
                ) : (
                  <ChevronDown aria-hidden="true" />
                )}
              </IconButton>
            )}
          </Controls>
        )}
        {shown.has("type") &&
          (type ? (
            <IssueTypeIcon type={type} className="@max-xl:hidden" />
          ) : (
            // The types of a project can come after its issues.
            <span className="size-4 shrink-0 @max-xl:hidden" />
          ))}
        {editing ? (
          <TitleInput issue={issue} onDone={onEditDone} className="h-7 min-w-0 flex-1" />
        ) : (
          <PanelLink
            issueKey={issue.key}
            data-row-link=""
            data-issue={context ? undefined : issue.id}
            aria-current={open || undefined}
            // The link covers the whole row, below the buttons.
            className="min-w-0 flex-1 select-none truncate outline-none after:absolute after:inset-0 focus-visible:ring-0"
            {...link}
          >
            {issue.title}
          </PanelLink>
        )}
      </div>
      {/* With little room only what blocks the issue. */}
      <span className="flex min-w-0 max-w-1/2 shrink-0 items-center gap-3 overflow-hidden empty:hidden @max-xl:hidden @max-4xl:[&:not(:has([data-blocked]))]:hidden @max-4xl:[&>:not([data-blocked])]:hidden">
        <FieldMarks issue={issue} lookup={lookup} shown={shown} />
      </span>
      {shown.has("labels") && (
        <RowLabels
          issue={issue}
          labels={lookup.labels(issue)}
          editable={editable}
          beside={shown.has("due")}
          onChange={(label_ids) => onUpdate({ id: issue.id, label_ids })}
        />
      )}
      {shown.has("due") && (
        <Controls className={rowDueClass}>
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
        <OwnerName id={issue.assignee_id} lookup={lookup} className="hidden shrink-0 sm:inline" />
      )}
      {shown.has("assignee") && (
        <Controls className="w-5 justify-center">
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
    </div>
  );
});

/** The labels open their picker themselves. Without any, a button appears where they would end. */
function RowLabels({
  issue,
  labels,
  editable,
  beside,
  onChange,
}: {
  issue: Issue;
  labels: Label[];
  editable: boolean;
  /** The column of the due date follows and leaves room for the button in front of its dates. */
  beside: boolean;
  onChange: (labelIds: string[]) => void;
}) {
  const name = t("issues.field.labels");
  const names = labels.map((label) => label.name).join(", ");
  const badges = (
    <>
      {labels.slice(0, 2).map((label) => (
        <LabelBadge
          key={label.id}
          label={label}
          className="max-w-28 group-hover/labels:border-foreground/25"
        />
      ))}
      {labels.length > 2 && (
        <span className="text-muted-foreground text-xs tabular-nums">+{labels.length - 2}</span>
      )}
    </>
  );
  if (!editable) {
    if (labels.length === 0) return null;
    return (
      <span title={names} className="flex shrink-0 items-center gap-1 @max-4xl:hidden">
        {badges}
      </span>
    );
  }
  const empty = labels.length === 0;
  return (
    // An empty column takes no room, not even its gap.
    <Controls
      className={cn("@max-4xl:hidden", empty && (beside ? "-ml-4 w-0" : "w-4 justify-center"))}
    >
      <LabelPicker
        value={issue.label_ids}
        onChange={onChange}
        trigger={
          empty ? (
            <IconButton
              size="icon-xs"
              label={name}
              shortcut="labels"
              className={cn(
                "text-muted-foreground opacity-0 focus-visible:opacity-100 group-hover/row:opacity-100 aria-expanded:opacity-100",
                beside && "absolute left-1",
              )}
            >
              <Tag aria-hidden="true" />
            </IconButton>
          ) : (
            <IconButton
              size="xs"
              label={`${name}: ${names}`}
              shortcut="labels"
              className="group/labels rounded-md border-0 px-0 focus-visible:ring-2 font-normal active:scale-100 hover:bg-transparent data-[state=open]:bg-transparent dark:hover:bg-transparent"
            >
              {badges}
            </IconButton>
          )
        }
      />
    </Controls>
  );
}

export function assigneeName(issue: Issue, lookup: Lookup): string {
  if (!issue.assignee_id) return t("common.userPicker.unassigned");
  const assignee = lookup.user(issue.assignee_id);
  return assignee ? personName(assignee) : t("common.unknownUser");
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
        edge="end"
        label={label}
        shortcut="due"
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
      edge="end"
      label={`${label}: ${text}${overdue ? `, ${t("issues.mark.overdue")}` : ""}`}
      shortcut="due"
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
