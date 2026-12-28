import { Link } from "@tanstack/react-router";
import {
  Bot,
  CalendarArrowUp,
  CalendarDays,
  Check,
  CircleSlash2,
  CornerLeftUp,
  Gauge,
  IterationCw,
  ListTree,
  ListX,
  MessageSquare,
} from "lucide-react";
import type { ComponentProps, ReactNode } from "react";
import type { AgentState, CustomField, FieldValue, Issue, ProjectDetail } from "@/api/types";
import { PersonName } from "@/components/person-name";
import { UserAvatar } from "@/components/user-avatar";
import { ChecklistCount, FailedBuildMark, PullRequestMark } from "@/features/issue-extras";
import { missingName } from "@/features/standards";
import { t } from "@/i18n";
import { formatDateTime, formatDay, formatNumber, formatRelative, toDay } from "@/lib/format";
import { personName } from "@/lib/person";
import { cn } from "@/lib/utils";
import type { Lookup } from "./lookup";
import type { ShownFields } from "./shown-fields";

function Mark({ className, ...props }: ComponentProps<"span">) {
  return (
    <span
      className={cn(
        "inline-flex h-5 shrink-0 items-center gap-1 text-muted-foreground text-xs tabular-nums [&_svg]:size-3.5",
        className,
      )}
      {...props}
    />
  );
}

/** Overdue dates say so in words for screen readers and on hover. */
export function DueMark({ issue, lookup }: { issue: Issue; lookup: Lookup }) {
  if (!issue.due_date) return null;
  const overdue = lookup.isOverdue(issue);
  return (
    <Mark
      className={cn(overdue && "font-medium text-destructive")}
      title={overdue ? t("issues.mark.overdue") : t("issues.field.due")}
    >
      <CalendarDays aria-hidden="true" />
      {formatDay(issue.due_date)}
      {overdue && <span className="sr-only">{t("issues.mark.overdue")}</span>}
    </Mark>
  );
}

export function ChildProgress({ issue }: { issue: Issue }) {
  if (issue.child_count === 0) return null;
  const label = t("issues.mark.children", {
    done: issue.child_done_count,
    total: issue.child_count,
  });
  return (
    <Mark title={label}>
      <ListTree aria-hidden="true" />
      <span aria-hidden="true">
        {issue.child_done_count}/{issue.child_count}
      </span>
      <span className="sr-only">{label}</span>
    </Mark>
  );
}

export function BlockedMark({ issue }: { issue: Issue }) {
  if (!issue.blocked || issue.resolved_at !== null) return null;
  return (
    <Mark data-blocked="" className="font-medium text-destructive">
      <CircleSlash2 aria-hidden="true" />
      {t("issues.mark.blocked")}
    </Mark>
  );
}

/** What the agent of an issue does or waits for, in few words. */
export function agentStateText(state: AgentState, asked: Issue["open_question"]) {
  return t(
    state === "waiting" && asked === "plan" ? "issues.agent.waitingPlan" : `issues.agent.${state}`,
  );
}

function AgentMark({ issue }: { issue: Issue }) {
  const { agent_state: state, agent_seen_at: seenAt } = issue;
  if (!state) return null;
  const waiting = state !== "queued" && state !== "working";
  return (
    <Mark
      className={cn(waiting && "font-medium text-foreground")}
      title={
        state === "quiet" && seenAt
          ? t("issues.agent.lastSeen", { when: formatRelative(seenAt) })
          : undefined
      }
    >
      <Bot aria-hidden="true" />
      {agentStateText(state, issue.open_question)}
    </Mark>
  );
}

/** What the standard of the type asks for and the issue lacks, by name on hover. */
function IncompleteMark({ issue, project }: { issue: Issue; project?: ProjectDetail }) {
  if (issue.standard_missing.length === 0) return null;
  const names = issue.standard_missing.map((item) => missingName(item, project?.fields));
  const label = t("issues.mark.missing", { names: names.join(", ") });
  return (
    <Mark title={label}>
      <ListX aria-hidden="true" />
      <span aria-hidden="true">{t("issues.mark.incomplete")}</span>
      <span className="sr-only">{label}</span>
    </Mark>
  );
}

/** A custom field as text, or null when it has nothing to show. */
function fieldText(field: CustomField, value: FieldValue | undefined, lookup: Lookup) {
  if (value === undefined || value === null || value === "" || value === false) return null;
  if (Array.isArray(value)) return value.join(", ") || null;
  if (typeof value === "number") return formatNumber(value);
  if (typeof value === "boolean") return null;
  if (field.type === "date") return formatDay(value);
  if (field.type === "user") {
    const user = lookup.user(value);
    return user ? personName(user) : t("common.unknownUser");
  }
  return field.type === "url" ? value.replace(/^https?:\/\//i, "") : value;
}

function CustomFieldMark({
  field,
  value,
  lookup,
}: {
  field: CustomField;
  value: FieldValue | undefined;
  lookup: Lookup;
}) {
  const text = fieldText(field, value, lookup);
  if (text === null && value !== true) return null;
  return (
    <Mark className="min-w-0 max-w-48 shrink" title={text ? `${field.name}: ${text}` : field.name}>
      <span className="shrink-0">{field.name}</span>
      {text === null ? (
        <Check aria-hidden="true" className="shrink-0" />
      ) : (
        <span className="truncate text-foreground">{text}</span>
      )}
    </Mark>
  );
}

/**
 * Everything about an issue that has no place of its own on a card or row, as far as it is
 * switched on. What blocks it and what its agent does always show. Renders nothing when empty.
 */
export function FieldMarks({
  issue,
  lookup,
  shown,
}: {
  issue: Issue;
  lookup: Lookup;
  shown: ShownFields;
}) {
  const project = lookup.project(issue);
  const sprint = shown.has("sprint") ? lookup.sprint(issue) : undefined;
  const parent = shown.has("parent") ? lookup.parent(issue) : undefined;
  const reporter = shown.has("reporter") ? lookup.user(issue.reporter_id) : undefined;
  return (
    <>
      <BlockedMark issue={issue} />
      <AgentMark issue={issue} />
      {shown.has("standard") && <IncompleteMark issue={issue} project={project} />}
      {shown.has("start") && issue.start_date && (
        <Mark title={t("issues.field.start")}>
          <CalendarArrowUp aria-hidden="true" />
          <span className="sr-only">{t("issues.field.start")}</span>
          {formatDay(issue.start_date)}
        </Mark>
      )}
      {shown.has("estimate") && issue.estimate !== null && (
        <Mark title={t("issues.field.estimate")}>
          <Gauge aria-hidden="true" />
          <span className="sr-only">{t("issues.field.estimate")}</span>
          {formatNumber(issue.estimate)}
        </Mark>
      )}
      {shown.has("pull_request") && <PullRequestMark issue={issue} />}
      {shown.has("pull_request") && <FailedBuildMark issue={issue} />}
      {shown.has("checklist") && <ChecklistCount issue={issue} />}
      {shown.has("children") && <ChildProgress issue={issue} />}
      {shown.has("comments") && issue.comment_count > 0 && (
        <Mark title={t("issues.comments.title")}>
          <MessageSquare aria-hidden="true" />
          <span className="sr-only">{t("issues.comments.title")}</span>
          {formatNumber(issue.comment_count)}
        </Mark>
      )}
      {sprint && (
        <Mark className="min-w-0 max-w-40 shrink" title={t("issues.field.sprint")}>
          <IterationCw aria-hidden="true" className="shrink-0" />
          <span className="truncate">{sprint.name}</span>
        </Mark>
      )}
      {parent && (
        <Mark
          className="min-w-0 max-w-48 shrink"
          title={`${t("issues.field.parent")}: ${parent.key} ${parent.title}`}
        >
          <CornerLeftUp aria-hidden="true" className="shrink-0" />
          <span className="truncate">{parent.title}</span>
        </Mark>
      )}
      {project?.fields.map(
        (field) =>
          shown.has(`field:${field.id}`) && (
            <CustomFieldMark
              key={field.id}
              field={field}
              value={issue.fields[field.id]}
              lookup={lookup}
            />
          ),
      )}
      {reporter && (
        <Mark
          className="min-w-0 max-w-48 shrink"
          title={`${t("issues.field.reporter")}: ${personName(reporter)}`}
        >
          <UserAvatar user={reporter} size="sm" decorative />
          <PersonName user={reporter} />
        </Mark>
      )}
      {shown.has("created") && (
        <Mark title={formatDateTime(issue.created_at)}>
          {t("issues.mark.created", { date: formatDay(toDay(new Date(issue.created_at))) })}
        </Mark>
      )}
      {shown.has("updated") && (
        <Mark title={formatDateTime(issue.updated_at)}>
          {t("issues.mark.updated", { date: formatDay(toDay(new Date(issue.updated_at))) })}
        </Mark>
      )}
    </>
  );
}

/** A link that opens an issue beside the current screen. */
export function PanelLink({
  issueKey,
  ...props
}: { issueKey: string } & Omit<ComponentProps<"a">, "href">) {
  return (
    <Link
      to="."
      search={(previous) => ({ ...previous, issue: issueKey })}
      draggable={false}
      // The screen stays the same. The panel looks at this name and loads the issue ahead.
      preload={false}
      data-issue-key={issueKey}
      {...props}
    />
  );
}

/**
 * Names the owner beside an agent's avatar when another person has a lookalike agent sharing the
 * same single-letter owner badge.
 */
export function OwnerName({
  id,
  lookup,
  className,
}: {
  id: string | null;
  lookup: Lookup;
  className?: string;
}) {
  const owner = lookup.owner(id);
  if (!owner?.sameBadge) return null;
  // The picture beside it has the full name for screen readers.
  return (
    <span
      aria-hidden="true"
      className={cn("max-w-24 truncate text-muted-foreground text-xs", className)}
    >
      {owner.short}
    </span>
  );
}

/** Buttons on a card or row. Neither they nor their menus start a drag or open the issue. */
export function Controls({ className, children }: { className?: string; children: ReactNode }) {
  return (
    <div data-controls="" className={cn("relative z-10 flex shrink-0 items-center", className)}>
      {children}
    </div>
  );
}
