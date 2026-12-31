import { Link, useNavigate } from "@tanstack/react-router";
import { ArrowLeft, Trash2 } from "lucide-react";
import { useState } from "react";
import {
  useDeleteImport,
  useDeleteImportConnection,
  useImportConnection,
  useImportConnections,
  useImportRun,
  useImports,
} from "@/api/imports";
import { useWorkspaceAccess } from "@/api/members";
import type { ImportConnection, ImportRun, Workspace } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { ErrorState } from "@/components/error-state";
import { Actions, Section } from "@/components/layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Rows, RowText } from "@/features/settings/components/layout";
import { RowsSkeleton } from "@/features/settings/skeletons";
import { t } from "@/i18n";
import { formatDay, toDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { ConnectForm, ProjectsStep } from "./connect-step";
import { DryRunStep } from "./dry-run-step";
import { primaryCountSummary, stateBadgeClass, stateBadgeVariant, stateLabel } from "./format";
import { ProgressStep, ReportStep } from "./progress-report-step";

type StepId = "connect" | "projects" | "check" | "run" | "report";
const steps: readonly StepId[] = ["connect", "projects", "check", "run", "report"];

function currentStepOf(connectionId: string | undefined, run: ImportRun | undefined): StepId {
  if (run) {
    if (run.mode === "dry_run") {
      return run.state === "done" && run.dry_run ? "check" : "check";
    }
    return run.state === "done" ? "report" : "run";
  }
  if (connectionId) return "projects";
  return "connect";
}

/** One screen for the complete Jira move, from address and token to final report. */
export function JiraImportPage({
  workspace,
  importId,
  connectionId,
}: {
  workspace: Workspace;
  importId?: string;
  connectionId?: string;
}) {
  const navigate = useNavigate();
  const { writeShared, limited } = useWorkspaceAccess(workspace);
  const runs = useImports(workspace.id, writeShared);
  const connections = useImportConnections(workspace.id, writeShared);
  const activeRun = useImportRun(importId);
  const effectiveConnId = activeRun.data?.connection_id ?? connectionId;
  const activeConnection = useImportConnection(effectiveConnId ?? undefined);
  const deleteConnection = useDeleteImportConnection(workspace.id);
  const deleteRun = useDeleteImport(workspace.id);

  const [removingConn, setRemovingConn] = useState<string | null>(null);
  const [removingRun, setRemovingRun] = useState<string | null>(null);

  const go = (search: { import?: string; connection?: string }) =>
    void navigate({
      to: "/settings/w/$slug/transfer/jira",
      params: { slug: workspace.slug },
      search,
    });

  if (limited === undefined) {
    return <RowsSkeleton two rows={4} icons={0} />;
  }
  if (!writeShared) {
    return <p className="text-muted-foreground">{t("imports.jira.restricted")}</p>;
  }

  const run = importId ? activeRun.data : undefined;
  const conn = effectiveConnId
    ? (activeConnection.data ?? connections.data?.find((item) => item.id === effectiveConnId))
    : undefined;
  const step = currentStepOf(connectionId, run);
  const stepIndex = steps.indexOf(step);

  return (
    <div className="grid min-w-0 grid-cols-1 gap-8">
      <div className="flex min-w-0 flex-wrap items-center justify-between gap-3 border-b pb-3">
        <ol className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-xs">
          {steps.map((id, idx) => (
            <li
              key={id}
              aria-current={idx === stepIndex ? "step" : undefined}
              className={cn(
                "flex items-center gap-2",
                idx === stepIndex ? "font-medium text-foreground" : "text-muted-foreground",
              )}
            >
              <span>{t(`imports.jira.step.${id}`)}</span>
              {idx < steps.length - 1 && <span aria-hidden="true">/</span>}
            </li>
          ))}
        </ol>
        {(importId || connectionId) && (
          <Button variant="ghost" size="sm" edge="end" onClick={() => go({})}>
            <ArrowLeft aria-hidden="true" />
            {t("imports.jira.backToList")}
          </Button>
        )}
      </div>

      {importId && activeRun.isPending && <RowsSkeleton two rows={4} icons={0} />}
      {importId && activeRun.isError && (
        <ErrorState error={activeRun.error} onRetry={() => void activeRun.refetch()} />
      )}
      {importId && run && run.mode === "dry_run" && run.state === "done" && run.dry_run && (
        <DryRunStep
          key={run.id}
          workspace={workspace}
          run={run}
          connection={conn}
          onStarted={(next) => go({ import: next.id })}
          onDelete={() => setRemovingRun(run.id)}
        />
      )}
      {importId &&
        run &&
        !(run.mode === "dry_run" && run.state === "done" && run.dry_run) &&
        (run.mode === "import" && run.state === "done" ? (
          <ReportStep
            workspace={workspace}
            run={run}
            connection={conn}
            onRerun={(next) => go({ import: next.id })}
            onRemoveConnection={() => conn && setRemovingConn(conn.id)}
            onDelete={() => setRemovingRun(run.id)}
          />
        ) : (
          <ProgressStep
            workspace={workspace}
            run={run}
            connection={conn}
            onDelete={() => setRemovingRun(run.id)}
          />
        ))}

      {!importId && connectionId && activeConnection.isPending && (
        <RowsSkeleton two rows={3} icons={0} />
      )}
      {!importId && connectionId && activeConnection.isError && (
        <ErrorState
          error={activeConnection.error}
          onRetry={() => void activeConnection.refetch()}
        />
      )}
      {!importId && connectionId && activeConnection.data && (
        <ProjectsStep
          workspaceId={workspace.id}
          connection={activeConnection.data}
          onChecked={(next) => go({ import: next.id })}
          onRemoveConnection={() => setRemovingConn(activeConnection.data.id)}
        />
      )}

      {!importId && !connectionId && (
        <div className="grid min-w-0 grid-cols-1 gap-8">
          <ConnectForm
            workspaceId={workspace.id}
            onConnected={(next) => go({ connection: next.id })}
          />
          {connections.data && connections.data.length > 0 && (
            <Section title={t("imports.jira.savedConnections")}>
              <Rows
                items={connections.data}
                rowKey={(item) => item.id}
                empty={{ title: t("imports.jira.noRuns") }}
              >
                {(item: ImportConnection) => {
                  const tokenText = item.has_token
                    ? item.token_expires_at
                      ? t("imports.jira.tokenExpires", {
                          date: formatDay(toDay(new Date(item.token_expires_at))),
                        })
                      : t("imports.jira.tokenSaved")
                    : t("imports.jira.tokenMissing");
                  return (
                    <>
                      <RowText
                        title={item.address}
                        meta={[t(`imports.jira.connect.kind.${item.kind}`), item.account, tokenText]
                          .filter(Boolean)
                          .join(" · ")}
                      />
                      <Actions>
                        <Button
                          variant="outline"
                          size="sm"
                          onClick={() => go({ connection: item.id })}
                        >
                          {t("imports.jira.useConnection")}
                        </Button>
                        <Button
                          variant="ghost"
                          size="icon-sm"
                          aria-label={t("imports.jira.removeConnection")}
                          className="text-muted-foreground"
                          onClick={() => setRemovingConn(item.id)}
                        >
                          <Trash2 aria-hidden="true" />
                        </Button>
                      </Actions>
                    </>
                  );
                }}
              </Rows>
            </Section>
          )}
          <Section title={t("imports.jira.recentRuns")}>
            {runs.isPending ? (
              <RowsSkeleton two rows={2} icons={0} />
            ) : runs.isError ? (
              <ErrorState error={runs.error} onRetry={() => void runs.refetch()} />
            ) : (
              <Rows
                items={runs.data}
                rowKey={(item) => item.id}
                empty={{ title: t("imports.jira.noRuns") }}
              >
                {(item) => {
                  const label = item.target_key
                    ? `${item.source_key} → ${item.target_key}`
                    : item.source_key;
                  const summary = primaryCountSummary(item);
                  return (
                    <>
                      <RowText
                        title={item.source_name ? `${label} · ${item.source_name}` : label}
                        meta={[t(`imports.jira.mode.${item.mode}`), summary]
                          .filter(Boolean)
                          .join(" · ")}
                      />
                      <Badge
                        variant={stateBadgeVariant(item.state)}
                        className={stateBadgeClass(item.state)}
                      >
                        {stateLabel(item.state)}
                      </Badge>
                      <Actions>
                        <Button variant="outline" size="sm" asChild>
                          <Link
                            to="/settings/w/$slug/transfer/jira"
                            params={{ slug: workspace.slug }}
                            search={{ import: item.id }}
                          >
                            {t("imports.jira.openRun")}
                          </Link>
                        </Button>
                      </Actions>
                    </>
                  );
                }}
              </Rows>
            )}
          </Section>
        </div>
      )}

      <ConfirmDialog
        open={removingConn !== null}
        onOpenChange={() => setRemovingConn(null)}
        title={t("imports.jira.removeConnectionTitle")}
        description={t("imports.jira.removeConnectionHint")}
        confirmLabel={t("imports.jira.removeConnection")}
        onConfirm={async () => {
          if (!removingConn) return;
          await deleteConnection.mutateAsync(removingConn);
          if (connectionId === removingConn) go({});
        }}
      />
      <ConfirmDialog
        open={removingRun !== null}
        onOpenChange={() => setRemovingRun(null)}
        title={t("imports.jira.deleteRunTitle")}
        description={t("imports.jira.deleteRunHint")}
        confirmLabel={t("imports.jira.deleteRun")}
        onConfirm={async () => {
          if (!removingRun) return;
          await deleteRun.mutateAsync(removingRun);
          if (importId === removingRun) go({});
        }}
      />
    </div>
  );
}
