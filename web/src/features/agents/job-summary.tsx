import { Link } from "@tanstack/react-router";
import { type ReactNode, useState } from "react";
import type { JobSummary, JobSummaryIssue, JobSummaryOpenEnd, JobSummaryPull } from "@/api/types";
import { ErrorState } from "@/components/error-state";
import { t } from "@/i18n";
import { formatCompact } from "@/lib/format";
import { cn } from "@/lib/utils";

function formatSummaryWorkTime(ms: number): string {
  const secs = Math.floor(Math.max(0, ms) / 1000);
  if (secs < 60) return `${Math.max(1, secs)} s`;
  const mins = Math.floor(secs / 60);
  if (mins < 60) return `${mins} min`;
  const hours = Math.floor(mins / 60);
  const rem = mins % 60;
  return rem === 0 ? `${hours} h` : `${hours} h ${rem} min`;
}

function safeExternalUrl(url: string): string | null {
  const trimmed = url.trim();
  if (trimmed.startsWith("https://") || trimmed.startsWith("http://")) return trimmed;
  return null;
}

function pullDotClass(pr: JobSummaryPull): string {
  if (pr.build_state === "failed") return "bg-[var(--tag-red)]";
  if (pr.build_state === "running") return "bg-[var(--tag-amber)]";
  if (pr.build_state === "passed") return "bg-[var(--tag-green)]";
  if (pr.state === "draft" || pr.state === "closed") return "bg-muted-foreground/45";
  return "bg-[var(--tag-green)]";
}

function pullStateText(pr: JobSummaryPull): string {
  const base = t(`agents.run.summary.prState.${pr.state}`);
  if (!pr.build_state) return base;
  return `${base}, ${t(`agents.run.summary.checks.${pr.build_state}`)}`;
}

function openEndText(item: JobSummaryOpenEnd): string {
  if (item.kind === "question") return t("agents.run.summary.openQuestion");
  if (item.kind === "plan") return t("agents.run.summary.openPlan");
  if (item.count && item.count > 0) {
    return t("agents.run.summary.openUnpushedCommits", { count: item.count });
  }
  return t("agents.run.summary.openUnpushed");
}

function issueChangeText(change: string): string {
  switch (change) {
    case "title":
      return t("issues.field.title");
    case "type_id":
      return t("issues.field.type");
    case "priority":
      return t("issues.field.priority");
    case "assignee_id":
      return t("issues.field.assignee");
    case "reporter_id":
      return t("issues.field.reporter");
    case "repo_id":
      return t("issues.field.repo");
    case "sprint_id":
      return t("issues.field.sprint");
    case "parent_id":
      return t("issues.field.parent");
    case "release_ids":
      return t("issues.field.releases");
    case "start_date":
      return t("issues.field.start");
    case "due_date":
      return t("issues.field.due");
    case "estimate":
      return t("issues.field.estimate");
    case "labels":
    case "label_ids":
      return t("issues.field.labels");
    case "description":
      return t("agents.run.summary.change.description");
    case "handover":
      return t("agents.run.summary.change.handover");
    case "links":
      return t("agents.run.summary.change.links");
    case "resolved":
      return t("agents.run.summary.change.resolved");
    case "reopened":
      return t("agents.run.summary.change.reopened");
    case "deleted":
      return t("agents.run.summary.change.deleted");
    case "restored":
      return t("agents.run.summary.change.restored");
    default:
      return t("agents.run.summary.change.other");
  }
}

function issueChangesText(item: JobSummaryIssue): string {
  const parts: string[] = [];
  if (item.status_from && item.status_to) {
    parts.push(
      t("agents.run.summary.change.status", { from: item.status_from, to: item.status_to }),
    );
  }
  for (const change of item.changes ?? []) parts.push(issueChangeText(change));
  return [...new Set(parts)].join(", ") || item.title;
}

function SummaryRow({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex min-h-7 min-w-0 items-baseline gap-4 py-1 text-[13px] leading-5">
      <div className="w-[88px] shrink-0 font-normal text-muted-foreground">{label}</div>
      <div className="min-w-0 flex-1 break-words text-foreground">{children}</div>
    </div>
  );
}

interface JobSummaryPanelProps {
  slug: string;
  summary: JobSummary | undefined;
  isPending: boolean;
  isError: boolean;
  error: unknown;
  onRetry: () => void;
  onOpenBuilds?: () => void;
  /** Folded phone view above steps: shows pull request, code, and open ends with one word to expand. */
  fold?: boolean;
  className?: string;
}

/** Record-derived Result view shown in the right panel on desktop (and folded above steps on phone). */
export function JobSummaryPanel({
  slug,
  summary,
  isPending,
  isError,
  error,
  onRetry,
  onOpenBuilds,
  fold = false,
  className,
}: JobSummaryPanelProps) {
  const [expanded, setExpanded] = useState(false);

  if (isError) {
    return (
      <div className={className}>
        <h2 className="mb-2 font-semibold text-foreground text-sm leading-5">
          {t("agents.run.summary.title")}
        </h2>
        <ErrorState error={error} onRetry={onRetry} className="px-0 py-4 text-left" />
      </div>
    );
  }

  if (isPending || !summary) {
    return (
      <div className={className}>
        <h2 className="mb-2 font-semibold text-foreground text-sm leading-5">
          {t("agents.run.summary.title")}
        </h2>
        <p className="text-muted-foreground text-[13px] leading-5">{t("common.loading")}</p>
      </div>
    );
  }

  const showAll = !fold || expanded;

  const hasIssues = summary.issues.total > 0 || summary.issues.hidden > 0;
  const hasComments = summary.comments.total > 0 || summary.comments.hidden > 0;
  const hasPages = summary.pages.total > 0 || summary.pages.hidden > 0;
  const hasBrain = summary.brain.total > 0 || summary.brain.hidden > 0;
  const hasBuilds = Boolean(summary.builds);
  const hasTokens = summary.tokens_used > 0;
  const hasWorkTime = summary.work_ms > 0;
  const hasFoldedExtras =
    hasIssues || hasComments || hasPages || hasBrain || hasBuilds || hasTokens || hasWorkTime;

  const prUrl = summary.pull_request ? safeExternalUrl(summary.pull_request.url) : null;

  const codeParts: string[] = [];
  if (summary.code) {
    if (summary.code.commits > 0) {
      codeParts.push(t("agents.run.summary.commits", { count: summary.code.commits }));
    }
    if (summary.code.files_changed !== undefined) {
      codeParts.push(t("agents.run.summary.files", { count: summary.code.files_changed }));
    }
  }
  const hasDiffLines =
    summary.code &&
    (summary.code.lines_added !== undefined || summary.code.lines_removed !== undefined);

  return (
    <section aria-label={t("agents.run.summary.title")} className={className}>
      <div className="mb-2 flex items-baseline justify-between gap-2">
        <h2 className="font-semibold text-foreground text-sm leading-5">
          {t("agents.run.summary.title")}
        </h2>
        {fold && hasFoldedExtras && (
          <button
            type="button"
            onClick={() => setExpanded((prev) => !prev)}
            className="text-muted-foreground text-[13px] leading-5 underline-offset-4 hover:text-foreground hover:underline"
          >
            {expanded ? t("agents.run.summary.showLess") : t("agents.run.summary.showAll")}
          </button>
        )}
      </div>

      {summary.empty ? (
        <p className="text-muted-foreground text-[13px] leading-5">
          {t("agents.run.summary.empty")}
        </p>
      ) : (
        <div>
          {summary.pull_request && (
            <SummaryRow label={t("agents.run.summary.pullRequest")}>
              <div>
                {prUrl ? (
                  <a
                    href={prUrl}
                    target="_blank"
                    rel="noreferrer noopener"
                    className="underline-offset-4 hover:underline"
                  >
                    <span className="mr-2 text-muted-foreground tabular-nums">
                      #{summary.pull_request.number}
                    </span>
                    {summary.pull_request.title}
                  </a>
                ) : (
                  <>
                    <span className="mr-2 text-muted-foreground tabular-nums">
                      #{summary.pull_request.number}
                    </span>
                    {summary.pull_request.title}
                  </>
                )}
                <div className="text-muted-foreground">
                  <span
                    aria-hidden="true"
                    className={cn(
                      "mr-2 inline-block size-[7px] shrink-0 rounded-full align-[1px]",
                      pullDotClass(summary.pull_request),
                    )}
                  />
                  {pullStateText(summary.pull_request)}
                </div>
              </div>
            </SummaryRow>
          )}

          {summary.code && (codeParts.length > 0 || hasDiffLines) && (
            <SummaryRow label={t("agents.run.summary.code")}>
              {codeParts.length > 0 && <span className="tabular-nums">{codeParts.join(", ")}</span>}
              {hasDiffLines && (
                <span
                  className={cn(
                    "text-muted-foreground tabular-nums",
                    codeParts.length > 0 && "ml-1.5",
                  )}
                >
                  +{summary.code.lines_added ?? 0} −{summary.code.lines_removed ?? 0}
                </span>
              )}
            </SummaryRow>
          )}

          {showAll && hasIssues && (
            <SummaryRow label={t("agents.run.summary.issues")}>
              <div className="flex min-w-0 flex-col gap-0.5">
                {summary.issues.items.map((item) => (
                  <div key={item.id} className="min-w-0 break-words">
                    <Link
                      to="/w/$slug/issue/$key"
                      params={{ slug, key: item.key }}
                      className="mr-2 text-muted-foreground tabular-nums underline-offset-4 hover:text-foreground hover:underline"
                    >
                      {item.key}
                    </Link>
                    {item.action === "created" ? (
                      <>
                        <span>{item.title}</span>{" "}
                        <span className="text-muted-foreground">
                          {t("agents.run.summary.created")}
                        </span>
                      </>
                    ) : (
                      <span className="text-muted-foreground">{issueChangesText(item)}</span>
                    )}
                  </div>
                ))}
                {summary.issues.more > 0 && (
                  <div className="text-muted-foreground tabular-nums">
                    {t("agents.run.summary.more", { count: summary.issues.more })}
                  </div>
                )}
                {summary.issues.hidden > 0 && (
                  <div className="text-muted-foreground tabular-nums">
                    {t("agents.run.summary.hidden", { count: summary.issues.hidden })}
                  </div>
                )}
              </div>
            </SummaryRow>
          )}

          {showAll && hasComments && (
            <SummaryRow label={t("agents.run.summary.comments")}>
              <div>
                {summary.comments.total > 0 && (
                  <span className="tabular-nums">{summary.comments.total}</span>
                )}
                {summary.comments.hidden > 0 && (
                  <span
                    className={cn(
                      "text-muted-foreground tabular-nums",
                      summary.comments.total > 0 && "ml-1.5",
                    )}
                  >
                    {t("agents.run.summary.hidden", { count: summary.comments.hidden })}
                  </span>
                )}
              </div>
            </SummaryRow>
          )}

          {showAll && hasPages && (
            <SummaryRow label={t("agents.run.summary.wiki")}>
              <div className="flex min-w-0 flex-col gap-0.5">
                {summary.pages.items.map((page) => (
                  <div key={page.id} className="min-w-0 break-words">
                    {page.project_key ? (
                      <Link
                        to="/w/$slug/p/$projectKey/wiki/{-$pageId}"
                        params={{ slug, projectKey: page.project_key, pageId: page.id }}
                        className="underline-offset-4 hover:underline"
                      >
                        {page.title}
                      </Link>
                    ) : (
                      <Link
                        to="/w/$slug/wiki/{-$pageId}"
                        params={{ slug, pageId: page.id }}
                        className="underline-offset-4 hover:underline"
                      >
                        {page.title}
                      </Link>
                    )}
                  </div>
                ))}
                {summary.pages.more > 0 && (
                  <div className="text-muted-foreground tabular-nums">
                    {t("agents.run.summary.more", { count: summary.pages.more })}
                  </div>
                )}
                {summary.pages.hidden > 0 && (
                  <div className="text-muted-foreground tabular-nums">
                    {t("agents.run.summary.hidden", { count: summary.pages.hidden })}
                  </div>
                )}
              </div>
            </SummaryRow>
          )}

          {showAll && hasBrain && (
            <SummaryRow label={t("agents.run.summary.brain")}>
              <div>
                {summary.brain.total > 0 && (
                  <span className="tabular-nums">
                    {t("agents.run.summary.brainChanges", { count: summary.brain.total })}
                  </span>
                )}
                {summary.brain.hidden > 0 && (
                  <span
                    className={cn(
                      "text-muted-foreground tabular-nums",
                      summary.brain.total > 0 && "ml-1.5",
                    )}
                  >
                    {t("agents.run.summary.hidden", { count: summary.brain.hidden })}
                  </span>
                )}
              </div>
            </SummaryRow>
          )}

          {showAll && summary.builds && (
            <SummaryRow label={t("agents.run.summary.builds")}>
              {onOpenBuilds ? (
                <button
                  type="button"
                  onClick={onOpenBuilds}
                  className="text-left underline-offset-4 hover:underline"
                >
                  <span className="tabular-nums">{summary.builds.total}</span>
                  {summary.builds.failed > 0 && (
                    <span className="text-muted-foreground tabular-nums">
                      , {t("agents.run.summary.failed", { count: summary.builds.failed })}
                    </span>
                  )}
                </button>
              ) : (
                <>
                  <span className="tabular-nums">{summary.builds.total}</span>
                  {summary.builds.failed > 0 && (
                    <span className="text-muted-foreground tabular-nums">
                      , {t("agents.run.summary.failed", { count: summary.builds.failed })}
                    </span>
                  )}
                </>
              )}
            </SummaryRow>
          )}

          {showAll && hasTokens && (
            <SummaryRow label={t("agents.run.summary.tokens")}>
              <span className="tabular-nums">{formatCompact(summary.tokens_used)}</span>
              {summary.cache_read_tokens > 0 && (
                <span className="text-muted-foreground tabular-nums">
                  ,{" "}
                  {t("agents.run.cacheRead", { tokens: formatCompact(summary.cache_read_tokens) })}
                </span>
              )}
            </SummaryRow>
          )}

          {showAll && hasWorkTime && (
            <SummaryRow label={t("agents.run.summary.workTime")}>
              <span className="tabular-nums">{formatSummaryWorkTime(summary.work_ms)}</span>
            </SummaryRow>
          )}

          {summary.open_ends.length > 0 && (
            <SummaryRow label={t("agents.run.summary.open")}>
              <div className="flex min-w-0 flex-col gap-0.5">
                {summary.open_ends.map((item) => (
                  <div key={item.kind} className="min-w-0 break-words">
                    <span
                      aria-hidden="true"
                      className="mr-2 inline-block size-[7px] shrink-0 rounded-full bg-[var(--tag-amber)] align-[1px]"
                    />
                    {openEndText(item)}
                  </div>
                ))}
              </div>
            </SummaryRow>
          )}
        </div>
      )}
    </section>
  );
}
