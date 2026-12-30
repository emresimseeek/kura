import { AlertCircle, CheckCircle2, Clock, MinusCircle } from "lucide-react";
import { useAutomationRuns } from "@/api/automations";
import type { Automation, AutomationRunState } from "@/api/types";
import { ErrorState } from "@/components/error-state";
import { RelativeTime } from "@/components/relative-time";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { DialogBody, DialogFooter } from "@/components/ui/dialog";
import { openIssue } from "@/features/issues";
import { t, translateDetail } from "@/i18n";
import { formatDateTime } from "@/lib/format";
import { cn } from "@/lib/utils";
import { Modal } from "../components/form";

const stateMeta: Record<AutomationRunState, { icon: typeof Clock; className: string }> = {
  queued: { icon: Clock, className: "text-muted-foreground" },
  done: { icon: CheckCircle2, className: "text-[var(--tag-green)]" },
  skipped: { icon: MinusCircle, className: "text-muted-foreground" },
  failed: { icon: AlertCircle, className: "text-destructive" },
};

const knownActions = new Set(["set", "comment", "create_issue", "link", "notify", "start_agent"]);
// Matches maxRuleDepth in internal/service/automations.go. Runs beyond this are skipped to stop chains.
const maxChainDepth = 3;

export function RunsDialog({
  automation,
  onClose,
}: {
  automation: Automation;
  onClose: () => void;
}) {
  const runs = useAutomationRuns(automation.project_id, automation.id);
  const items = runs.data?.pages.flat() ?? [];

  return (
    <Modal
      open
      onOpenChange={(open) => !open && onClose()}
      title={t("settings.automations.runsTitle", { name: automation.name })}
      className="sm:max-w-2xl"
    >
      <DialogBody>
        {runs.isPending && <ListSkeleton rows={4} />}
        {runs.isError && (
          <ErrorState error={runs.error} onRetry={() => void runs.refetch()} className="py-6" />
        )}
        {runs.data && items.length === 0 && (
          <p className="py-6 text-center text-muted-foreground text-sm">
            {t("settings.automations.runsEmpty")}
          </p>
        )}
        {items.length > 0 && (
          <ul className="divide-y border-y">
            {items.map((run) => {
              const meta = stateMeta[run.state];
              const Icon = meta.icon;
              return (
                <li key={run.id} className="grid gap-1.5 py-2.5 text-sm">
                  <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                    <span
                      className={cn(
                        "inline-flex shrink-0 items-center gap-1 font-medium text-xs",
                        meta.className,
                      )}
                    >
                      <Icon aria-hidden="true" className="size-3.5" />
                      {t(`settings.automations.runState.${run.state}`)}
                    </span>
                    {run.issue_id && (
                      <button
                        type="button"
                        onClick={() => {
                          onClose();
                          if (run.issue_id) openIssue(run.issue_id);
                        }}
                        className="min-w-0 truncate rounded-sm text-left underline-offset-4 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                      >
                        {run.issue_key && (
                          <span className="mr-1.5 text-muted-foreground text-xs tabular-nums">
                            {run.issue_key}
                          </span>
                        )}
                        <span>{run.title || run.issue_id}</span>
                      </button>
                    )}
                    <span className="ml-auto flex shrink-0 items-center gap-2 text-muted-foreground text-xs tabular-nums">
                      {run.depth > 1 && run.depth <= maxChainDepth && (
                        <span>{t("settings.automations.run.depth", { depth: run.depth })}</span>
                      )}
                      {run.more !== undefined && run.more > 0 && (
                        <span>{t("settings.automations.run.more", { count: run.more })}</span>
                      )}
                      {run.starts_at && (
                        <span>
                          {t("settings.automations.run.startsAt", {
                            time: formatDateTime(run.starts_at),
                          })}
                        </span>
                      )}
                      <span title={formatDateTime(run.created_at)}>
                        <RelativeTime value={run.created_at} />
                      </span>
                    </span>
                  </div>
                  {run.reason && (
                    <p
                      className={cn(
                        "break-words text-xs",
                        run.state === "failed" ? "text-destructive" : "text-muted-foreground",
                      )}
                    >
                      {translateDetail(run.reason) ?? run.reason}
                    </p>
                  )}
                  {run.steps.length > 0 && (
                    <ul className="grid gap-1 border-l pl-3 text-muted-foreground text-xs">
                      {run.steps.map((step, index) => (
                        // biome-ignore lint/suspicious/noArrayIndexKey: steps have no id and are fixed per run
                        <li key={index} className="break-words">
                          <span className="font-medium text-foreground">
                            {knownActions.has(step.do)
                              ? t(
                                  `settings.automations.action.${step.do}` as "settings.automations.action.set",
                                )
                              : step.do}
                          </span>
                          {step.note && `: ${translateDetail(step.note) ?? step.note}`}
                        </li>
                      ))}
                    </ul>
                  )}
                </li>
              );
            })}
          </ul>
        )}
        {runs.hasNextPage && (
          <div className="flex justify-center pt-3">
            <Button
              variant="outline"
              size="sm"
              pending={runs.isFetchingNextPage}
              onClick={() => void runs.fetchNextPage()}
            >
              {t("settings.automations.runs.more")}
            </Button>
          </div>
        )}
      </DialogBody>
      <DialogFooter>
        <Button variant="outline" onClick={onClose}>
          {t("common.close")}
        </Button>
      </DialogFooter>
    </Modal>
  );
}
