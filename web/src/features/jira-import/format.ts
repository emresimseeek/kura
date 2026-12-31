import { ApiError } from "@/api/client";
import type {
  ImportCount,
  ImportRun,
  ImportState,
  JiraDryRunItem,
  JiraDryRunRefusal,
  JiraReportDiff,
} from "@/api/types";
import { t, translateDetail } from "@/i18n";
import type { ErrorMessages } from "@/lib/errors";

export function stateLabel(state: ImportState): string {
  return t(`imports.jira.state.${state}`);
}

export function stateBadgeVariant(
  state: ImportState,
): "default" | "secondary" | "destructive" | "outline" {
  switch (state) {
    case "running":
    case "waiting":
      return "secondary";
    case "failed":
      return "destructive";
    case "done":
      return "default";
    default:
      return "outline";
  }
}

export function stateBadgeClass(state: ImportState): string | undefined {
  if (state === "waiting") return "text-[var(--tag-amber)]";
  return undefined;
}

const knownStopReasons = new Set([
  "user",
  "no_progress",
  "auth_failed",
  "no_access",
  "access_lost",
  "token_missing",
  "connection_deleted",
  "source_missing",
  "address_blocked",
  "redirect_refused",
  "key_taken",
  "too_large",
  "not_implemented",
  "failed",
]);

export function stopReasonText(reason: string): string {
  if (!reason) return t("imports.jira.stopReason.failed");
  if (knownStopReasons.has(reason)) {
    return t(`imports.jira.stopReason.${reason}` as "imports.jira.stopReason.failed");
  }
  return translateDetail(reason) ?? reason;
}

export function runNeedsToken(run: ImportRun): boolean {
  return run.stop_reason === "auth_failed" || run.stop_reason === "token_missing";
}

const progressOrder = [
  "issues",
  "comments",
  "worklogs",
  "links",
  "files",
  "sprints",
  "releases",
] as const;

export function progressKindLabel(kind: string): string {
  switch (kind) {
    case "issues":
      return t("imports.jira.progress.kind.issues");
    case "comments":
      return t("imports.jira.progress.kind.comments");
    case "worklogs":
      return t("imports.jira.progress.kind.worklogs");
    case "links":
      return t("imports.jira.progress.kind.links");
    case "files":
      return t("imports.jira.progress.kind.files");
    case "sprints":
      return t("imports.jira.progress.kind.sprints");
    case "releases":
      return t("imports.jira.progress.kind.releases");
    default:
      return kind;
  }
}

export function progressEntries(counts: Record<string, ImportCount>): [string, ImportCount][] {
  const ordered: [string, ImportCount][] = [];
  const seen = new Set<string>();
  for (const kind of progressOrder) {
    const entry = counts[kind];
    if (entry && (entry.total > 0 || entry.done > 0)) {
      ordered.push([kind, entry]);
      seen.add(kind);
    }
  }
  for (const [kind, entry] of Object.entries(counts)) {
    if (!seen.has(kind) && (entry.total > 0 || entry.done > 0)) {
      ordered.push([kind, entry]);
    }
  }
  return ordered;
}

export function progressPercent(entry: ImportCount): number {
  if (entry.total <= 0) return entry.done > 0 ? 100 : 0;
  return Math.min(100, Math.round((entry.done / entry.total) * 100));
}

export function detailText(detail: string): string {
  return translateDetail(detail) ?? detail;
}

const suggestedKeyPattern = /such as ([A-Z][A-Z0-9]{1,9})\b/;

/** Jira-specific refusal copy that says what to do next instead of general code messages. */
export function jiraErrorMessages(error: unknown): ErrorMessages {
  if (!(error instanceof ApiError)) return {};
  const suggested = suggestedKeyPattern.exec(error.detail)?.[1];
  return {
    exists: suggested
      ? t("imports.jira.error.keyTakenSuggested", { key: suggested })
      : t("imports.jira.error.keyTaken"),
    needed: t("imports.jira.error.noStandardType"),
    rate_limited: t("imports.jira.error.rateLimited"),
    no_space: t("imports.jira.error.noSpace"),
    forbidden: t("imports.jira.error.forbidden"),
    session_required: t("imports.jira.error.sessionRequired"),
  };
}

const dryRunItemKinds = new Set([
  "archived_issues",
  "workflows",
  "roles_and_permissions",
  "project_lead",
  "restricted_issues",
  "restricted_comments",
  "restricted_worklogs",
  "restricted_files",
  "unmatched_restricted_files",
  "missing_issues",
  "links_to_left_out_issues",
  "parent_left_out",
  "component_leads_descriptions",
  "remaining_estimate",
  "earlier_sprints",
  "remote_links_dropped",
  "watchers",
  "votes",
  "missing_sprints",
  "resolution_date_not_done",
  "server_no_internal_comment_mark",
  "project_archived",
  "multiple_active_sprints",
  "subtasks_promoted",
  "text_truncated",
  "text_depth_exceeded",
  "title_too_long",
  "worklog_duration",
  "no_rank_field",
  "internal_comments",
  "label_case_merged",
  "epic_above_epic",
  "field_text_overflow",
]);

const unknownNodePattern = /^Unknown text node or macro (.+) kept as readable text$/;
const unsupportedFieldPattern = /^Custom field (.+) \((.+)\) is not imported$/;

export function dryRunItemText(item: JiraDryRunItem): string {
  if (item.kind === "unknown_text_node") {
    const name = unknownNodePattern.exec(item.detail)?.[1];
    if (name) return t("imports.jira.dryRun.item.unknown_text_node", { name });
  }
  if (item.kind === "unsupported_custom_field") {
    const match = unsupportedFieldPattern.exec(item.detail);
    if (match?.[1] && match[2]) {
      return t("imports.jira.dryRun.item.unsupported_custom_field", {
        name: match[1],
        schema: match[2],
      });
    }
  }
  if (dryRunItemKinds.has(item.kind)) {
    return t(`imports.jira.dryRun.item.${item.kind}` as "imports.jira.dryRun.item.archived_issues");
  }
  return detailText(item.detail);
}

const issueTooLargeCountPattern = /^(\d+) issue\(s\)/;

export function refusalText(item: JiraDryRunRefusal): string {
  switch (item.code) {
    case "key_invalid":
      return item.suggested_key
        ? t("imports.jira.refusal.key_invalidSuggested", {
            key: item.target,
            suggested: item.suggested_key,
          })
        : t("imports.jira.refusal.key_invalid", { key: item.target });
    case "key_taken":
      return item.suggested_key
        ? t("imports.jira.refusal.key_takenSuggested", {
            key: item.target,
            suggested: item.suggested_key,
          })
        : t("imports.jira.refusal.key_taken", { key: item.target });
    case "no_standard_type":
      return t("imports.jira.refusal.no_standard_type");
    case "issues_limit":
      return t("imports.jira.refusal.issues_limit");
    case "items_limit":
      return t("imports.jira.refusal.items_limit");
    case "issue_too_large": {
      const n = Number(issueTooLargeCountPattern.exec(item.detail)?.[1] ?? "0");
      return n > 0
        ? t("imports.jira.refusal.issue_too_largeCount", { count: n })
        : t("imports.jira.refusal.issue_too_large");
    }
    case "file_too_large":
      return t("imports.jira.refusal.file_too_large", { target: item.target });
    case "no_space":
      return t("imports.jira.refusal.no_space");
    case "label_too_long":
      return t("imports.jira.refusal.label_too_long", { target: item.target });
    case "field_too_many_options":
      return t("imports.jira.refusal.field_too_many_options", { target: item.target });
    case "option_too_long":
      return t("imports.jira.refusal.option_too_long", {
        target: item.target,
        count: item.size_bytes ?? 0,
      });
    case "estimate_out_of_range":
      return t("imports.jira.refusal.estimate_out_of_range", { count: item.size_bytes ?? 0 });
    case "start_after_due":
      return t("imports.jira.refusal.start_after_due", { count: item.size_bytes ?? 0 });
    default:
      return detailText(item.detail);
  }
}

const reportDiffKinds = new Set([
  "restricted_issues",
  "too_large_issues",
  "missing_issues",
  "issues_limit",
  "items_limit",
  "deleted_here",
  "issue_changed_since",
  "issue_renumbered",
  "restricted_comments",
  "internal_comments",
  "restricted_worklogs",
  "worklog_duration",
  "epic_as_relates",
  "subtasks_promoted",
  "parent_left_out",
  "links_left_out",
  "cross_project_links_waiting",
  "cross_project_links_resolved",
  "remote_links_dropped",
  "demoted_sprints",
  "earlier_sprints",
  "resolution_date_not_done",
  "field_text_overflow",
  "estimate_out_of_range",
  "start_after_due",
  "title_too_long",
  "text_truncated",
  "text_depth_exceeded",
  "label_too_long",
  "assignees_as_text",
  "watchers",
  "votes",
  "credit_withheld",
  "no_rank_field",
  "files_pending",
  "restricted_files",
  "unmatched_restricted_files",
  "file_too_large",
  "file_missing",
  "file_refused",
  "file_failed",
  "history_line_too_large",
  "history_items_left_out",
  "history_missing",
]);

const priorityMergedPattern = /^Priorities merged into (none|low|medium|high|urgent): (.+)$/;
const relatesLinkPattern = /^Jira link type "(.+)" became relates$/;

export function reportDiffText(diff: JiraReportDiff): string {
  if (diff.kind === "priority_merged") {
    const match = priorityMergedPattern.exec(diff.detail);
    if (match?.[1] && match[2]) {
      return t("imports.jira.report.diff.priority_merged", {
        priority: t(`common.priority.${match[1] as "none"}`),
        names: match[2],
      });
    }
  }
  if (diff.kind === "relates_link_type") {
    const name = relatesLinkPattern.exec(diff.detail)?.[1];
    if (name) return t("imports.jira.report.diff.relates_link_type", { name });
  }
  if (reportDiffKinds.has(diff.kind)) {
    return t(
      `imports.jira.report.diff.${diff.kind}` as "imports.jira.report.diff.restricted_issues",
    );
  }
  return detailText(diff.detail);
}

export function reportRowLabel(kind: string): string {
  switch (kind) {
    case "issues":
      return t("imports.jira.report.row.issues");
    case "comments":
      return t("imports.jira.report.row.comments");
    case "worklogs":
      return t("imports.jira.report.row.worklogs");
    case "links":
      return t("imports.jira.report.row.links");
    case "remote_links":
      return t("imports.jira.report.row.remote_links");
    case "statuses":
      return t("imports.jira.report.row.statuses");
    case "types":
      return t("imports.jira.report.row.types");
    case "custom_fields":
      return t("imports.jira.report.row.custom_fields");
    case "labels":
      return t("imports.jira.report.row.labels");
    case "releases":
      return t("imports.jira.report.row.releases");
    case "sprints":
      return t("imports.jira.report.row.sprints");
    case "files":
      return t("imports.jira.report.row.files");
    case "history":
      return t("imports.jira.report.row.history");
    default:
      return kind;
  }
}

export function primaryCountSummary(run: ImportRun): string | null {
  const issues = run.counts.issues;
  if (!issues || (issues.total === 0 && issues.done === 0)) return null;
  return `${t("imports.jira.progress.kind.issues")}: ${t("imports.jira.progress.line", {
    done: issues.done,
    total: issues.total,
  })}`;
}
