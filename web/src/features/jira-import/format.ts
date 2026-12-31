import type { ImportCount, ImportRun, ImportState } from "@/api/types";
import { t, translateDetail } from "@/i18n";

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
