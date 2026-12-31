import { Link } from "@tanstack/react-router";
import { AlertCircle, ChevronDown, ExternalLink, RotateCw, Square, Trash2 } from "lucide-react";
import { useId, useState } from "react";
import { isApiError } from "@/api/client";
import { useImportReport, useResumeImport, useStartImport, useStopImport } from "@/api/imports";
import type { ImportConnection, ImportRun, Workspace } from "@/api/types";
import { ErrorState, FormError } from "@/components/error-state";
import { Actions, Section } from "@/components/layout";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Progress } from "@/components/ui/progress";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { RowsSkeleton } from "@/features/settings/skeletons";
import { t } from "@/i18n";
import { formatDateTime, formatNumber } from "@/lib/format";
import { cn } from "@/lib/utils";
import { ReplaceTokenForm } from "./connect-step";
import {
  jiraErrorMessages,
  progressEntries,
  progressKindLabel,
  progressPercent,
  reportDiffText,
  reportRowLabel,
  runNeedsToken,
  stateBadgeClass,
  stateBadgeVariant,
  stateLabel,
  stopReasonText,
} from "./format";

export function ProgressStep({
  workspace,
  run,
  connection,
  onDelete,
}: {
  workspace: Workspace;
  run: ImportRun;
  connection: ImportConnection | undefined;
  onDelete: () => void;
}) {
  const stop = useStopImport(workspace.id, run.id);
  const resume = useResumeImport(workspace.id, run.id);
  const active = run.state === "running" || run.state === "waiting";
  const entries = progressEntries(run.counts);
  const missingTokenError = isApiError(resume.error, "import_token_missing");
  const showReplaceToken =
    connection && (runNeedsToken(run) || (!connection.has_token && !active) || missingTokenError);

  return (
    <div className="grid min-w-0 grid-cols-1 gap-8">
      <Section
        title={t(
          run.mode === "dry_run" ? "imports.jira.mode.dry_run" : "imports.jira.progress.title",
        )}
        detail={
          <Badge variant={stateBadgeVariant(run.state)} className={stateBadgeClass(run.state)}>
            {stateLabel(run.state)}
          </Badge>
        }
        description={active ? t("imports.jira.leaveNote") : undefined}
      >
        {run.state === "waiting" && run.wait_until !== null && (
          <Alert>
            <AlertDescription className="text-[var(--tag-amber)]">
              {t("imports.jira.waitingUntil", { time: formatDateTime(run.wait_until) })}
            </AlertDescription>
          </Alert>
        )}
        {(run.state === "stopped" || run.state === "failed") && (
          <Alert variant={run.state === "failed" ? "destructive" : "default"}>
            <AlertCircle aria-hidden="true" />
            <AlertTitle>{stateLabel(run.state)}</AlertTitle>
            <AlertDescription>{stopReasonText(run.stop_reason)}</AlertDescription>
          </Alert>
        )}
        {run.mode === "dry_run" && active && (
          <p className="text-muted-foreground text-sm">{t("imports.jira.dryRun.checking")}</p>
        )}
        {entries.length > 0 && (
          <ul className="grid min-w-0 grid-cols-1 gap-4">
            {entries.map(([kind, entry]) => (
              <li key={kind} className="grid min-w-0 grid-cols-1 gap-1.5">
                <div className="flex items-center justify-between gap-2 text-sm">
                  <span className="font-medium">{progressKindLabel(kind)}</span>
                  <span className="text-muted-foreground text-xs tabular-nums">
                    {t("imports.jira.progress.line", { done: entry.done, total: entry.total })}
                  </span>
                </div>
                <Progress value={progressPercent(entry)} />
              </li>
            ))}
          </ul>
        )}
        {showReplaceToken && (
          <ReplaceTokenForm
            workspaceId={workspace.id}
            connection={connection}
            onSaved={() => resume.reset()}
          />
        )}
        <FormError
          error={stop.error ?? resume.error}
          messages={jiraErrorMessages(stop.error ?? resume.error)}
        />
        <div className="flex flex-wrap items-center gap-2">
          {active && (
            <Button
              variant="outline"
              pending={stop.isPending}
              disabled={stop.isPending}
              onClick={() => stop.mutate()}
            >
              <Square aria-hidden="true" />
              {t("imports.jira.progress.stop")}
            </Button>
          )}
          {(run.state === "stopped" || run.state === "failed") && (
            <Button
              pending={resume.isPending}
              disabled={
                resume.isPending ||
                missingTokenError ||
                (connection !== undefined && !connection.has_token)
              }
              onClick={() => resume.mutate()}
            >
              <RotateCw aria-hidden="true" />
              {t("imports.jira.progress.resume")}
            </Button>
          )}
          <Actions>
            <Button variant="outline" size="sm" onClick={onDelete}>
              <Trash2 aria-hidden="true" />
              {t("imports.jira.deleteRun")}
            </Button>
          </Actions>
        </div>
      </Section>
    </div>
  );
}

export function ReportStep({
  workspace,
  run,
  connection,
  onRerun,
  onRemoveConnection,
  onDelete,
}: {
  workspace: Workspace;
  run: ImportRun;
  connection: ImportConnection | undefined;
  onRerun: (next: ImportRun) => void;
  onRemoveConnection: () => void;
  onDelete: () => void;
}) {
  const report = useImportReport(run.id);
  const rerun = useStartImport(workspace.id);
  const [keysOpen, setKeysOpen] = useState(false);
  const keysId = useId();

  if (report.isPending) return <RowsSkeleton two rows={5} icons={0} />;
  if (report.isError) {
    return <ErrorState error={report.error} onRetry={() => void report.refetch()} />;
  }
  const data = report.data;
  const relatesEntries = Object.entries(data.relates_links).sort(([a], [b]) => a.localeCompare(b));
  const missingTokenError = isApiError(rerun.error, "import_token_missing");
  const hasToken = (connection?.has_token ?? false) && !missingTokenError;

  return (
    <div className="grid min-w-0 grid-cols-1 gap-8">
      <Section
        title={t("imports.jira.report.title")}
        detail={
          <div className="flex items-center gap-1.5">
            <Badge variant={stateBadgeVariant(data.state)} className={stateBadgeClass(data.state)}>
              {stateLabel(data.state)}
            </Badge>
            {data.second_run && (
              <Badge variant="outline">{t("imports.jira.report.secondRun")}</Badge>
            )}
          </div>
        }
        description={t("imports.jira.report.summary", {
          source: data.source_key,
          target: data.target_key,
        })}
        actions={
          <Actions>
            <Button asChild>
              <Link
                to="/w/$slug/p/$projectKey/list"
                params={{ slug: workspace.slug, projectKey: data.target_key }}
              >
                <ExternalLink aria-hidden="true" />
                {t("imports.jira.openProject", { key: data.target_key })}
              </Link>
            </Button>
          </Actions>
        }
      >
        {(data.incomplete_count > 0 || data.vouched || data.withheld) && (
          <div className="grid gap-1 text-muted-foreground text-sm">
            {data.incomplete_count > 0 && (
              <p>{t("imports.jira.report.incomplete", { count: data.incomplete_count })}</p>
            )}
            {data.vouched && <p>{t("imports.jira.report.vouched")}</p>}
            {data.withheld && <p>{t("imports.jira.report.withheld")}</p>}
          </div>
        )}
        <div className="min-w-0 rounded-md border">
          <Table className="@max-xl:block">
            <TableHeader className="@max-xl:sr-only">
              <TableRow>
                <TableHead className="first:pl-3">{t("imports.jira.report.col.kind")}</TableHead>
                <TableHead className="text-right">{t("imports.jira.report.col.jira")}</TableHead>
                <TableHead className="text-right">
                  {t("imports.jira.report.col.imported")}
                </TableHead>
                <TableHead className="text-right">
                  {t("imports.jira.report.col.existing")}
                </TableHead>
                <TableHead className="text-right">{t("imports.jira.report.col.skipped")}</TableHead>
                <TableHead className="text-right last:pr-3">
                  {t("imports.jira.report.col.difference")}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody className="@max-xl:block @max-xl:divide-y">
              {data.rows.map((row) => (
                <TableRow
                  key={row.kind}
                  className="@max-xl:grid @max-xl:grid-cols-3 @max-xl:gap-x-3 @max-xl:gap-y-2 @max-xl:border-0 @max-xl:px-3 @max-xl:py-2.5"
                >
                  <TableCell className="font-medium @max-xl:col-span-3 @max-xl:p-0 @xl:first:pl-3">
                    {reportRowLabel(row.kind)}
                  </TableCell>
                  <TableCell className="tabular-nums @max-xl:p-0 @max-xl:text-left @xl:text-right">
                    <span className="block font-normal text-muted-foreground text-xs @xl:hidden">
                      {t("imports.jira.report.col.jira")}
                    </span>
                    {formatNumber(row.jira_count)}
                  </TableCell>
                  <TableCell className="tabular-nums @max-xl:p-0 @max-xl:text-left @xl:text-right">
                    <span className="block font-normal text-muted-foreground text-xs @xl:hidden">
                      {t("imports.jira.report.col.imported")}
                    </span>
                    {formatNumber(row.imported_count)}
                  </TableCell>
                  <TableCell className="tabular-nums @max-xl:p-0 @max-xl:text-left @xl:text-right">
                    <span className="block font-normal text-muted-foreground text-xs @xl:hidden">
                      {t("imports.jira.report.col.existing")}
                    </span>
                    {formatNumber(row.existing_count)}
                  </TableCell>
                  <TableCell className="tabular-nums @max-xl:p-0 @max-xl:text-left @xl:text-right">
                    <span className="block font-normal text-muted-foreground text-xs @xl:hidden">
                      {t("imports.jira.report.col.skipped")}
                    </span>
                    {formatNumber(row.skipped_count)}
                  </TableCell>
                  <TableCell
                    className={cn(
                      "tabular-nums @max-xl:p-0 @max-xl:text-left @xl:last:pr-3 @xl:text-right",
                      row.difference !== 0 && "font-medium text-[var(--tag-amber)]",
                    )}
                  >
                    <span className="block font-normal text-muted-foreground text-xs @xl:hidden">
                      {t("imports.jira.report.col.difference")}
                    </span>
                    {formatNumber(row.difference)}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      </Section>

      <Section title={t("imports.jira.report.differences")}>
        {data.differences.length === 0 ? (
          <p className="text-muted-foreground text-sm">{t("imports.jira.report.noDifferences")}</p>
        ) : (
          <ul className="divide-y border-y">
            {data.differences.map((diff, idx) => (
              <li
                // biome-ignore lint/suspicious/noArrayIndexKey: report diffs have no unique id
                key={`${diff.kind}-${idx}`}
                className="flex min-w-0 items-start justify-between gap-4 py-2 text-sm"
              >
                <span className="min-w-0 break-words">{reportDiffText(diff)}</span>
                <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
                  {formatNumber(diff.count)}
                </span>
              </li>
            ))}
          </ul>
        )}
        {data.priority_merges.length > 0 && (
          <div className="grid gap-1 text-muted-foreground text-xs">
            <p className="font-medium text-foreground">{t("imports.jira.report.priorityMerges")}</p>
            {data.priority_merges.map((merge) => (
              <p key={merge.priority}>
                {t("imports.jira.map.priorityMerged", {
                  priority: t(`common.priority.${merge.priority}`),
                  names: merge.names.join(", "),
                })}
              </p>
            ))}
          </div>
        )}
        {relatesEntries.length > 0 && (
          <div className="grid gap-1 text-muted-foreground text-xs">
            <p className="font-medium text-foreground">{t("imports.jira.report.relatesLinks")}</p>
            {relatesEntries.map(([name, count]) => (
              <p key={name}>
                {name}: {formatNumber(count)}
              </p>
            ))}
          </div>
        )}
        {data.restricted_issue_keys.length > 0 && (
          <div className="min-w-0">
            <Button
              type="button"
              variant="ghost"
              size="sm"
              edge="start"
              aria-expanded={keysOpen}
              aria-controls={keysId}
              className="font-normal text-muted-foreground"
              onClick={() => setKeysOpen((prev) => !prev)}
            >
              {t("imports.jira.report.restrictedKeys", {
                count: data.restricted_issue_keys.length,
              })}
              <ChevronDown
                aria-hidden="true"
                className={cn(
                  "transition-transform duration-(--motion-menu) ease-(--motion-ease)",
                  keysOpen && "rotate-180",
                )}
              />
            </Button>
            <div id={keysId} hidden={!keysOpen} className="mt-1 grid gap-1">
              <p className="text-muted-foreground text-xs">
                {t("imports.jira.report.restrictedHint")}
              </p>
              <p className="max-h-40 overflow-y-auto rounded-md border p-2 font-mono text-xs break-words">
                {data.restricted_issue_keys.join(", ")}
              </p>
            </div>
          </div>
        )}
      </Section>

      {connection && (
        <Section
          title={t("imports.jira.report.rerun")}
          description={t("imports.jira.report.rerunHint")}
        >
          {!hasToken && (
            <ReplaceTokenForm
              workspaceId={workspace.id}
              connection={connection}
              onSaved={() => rerun.reset()}
            />
          )}
          <FormError error={rerun.error} messages={jiraErrorMessages(rerun.error)} />
          <div className="flex flex-wrap items-center gap-2">
            <Button
              variant="outline"
              pending={rerun.isPending}
              disabled={!hasToken || rerun.isPending}
              onClick={() => rerun.mutate({ id: run.id, input: {} }, { onSuccess: onRerun })}
            >
              <RotateCw aria-hidden="true" />
              {t("imports.jira.report.rerun")}
            </Button>
            {hasToken && (
              <Button variant="outline" size="sm" onClick={onRemoveConnection}>
                {t("imports.jira.removeToken")}
              </Button>
            )}
            <Actions>
              <Button variant="outline" size="sm" onClick={onDelete}>
                <Trash2 aria-hidden="true" />
                {t("imports.jira.deleteRun")}
              </Button>
            </Actions>
          </div>
        </Section>
      )}
      {!connection && (
        <div className="flex justify-end">
          <Button variant="outline" size="sm" onClick={onDelete}>
            <Trash2 aria-hidden="true" />
            {t("imports.jira.deleteRun")}
          </Button>
        </div>
      )}
    </div>
  );
}
