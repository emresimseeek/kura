import { ChevronDown, ChevronUp, FileText, Pencil, Terminal } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import {
  useJobSteps,
  useMessageJob,
  usePostTalkMessage,
  useStopJob,
  useTalkMessages,
} from "@/api/runners";
import type { AgentJob, AgentProposal, JobStep, TeamNode } from "@/api/types";
import { Markdown } from "@/components/editor";
import { ErrorState } from "@/components/error-state";
import { ScrollArea } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { AgentComposer } from "./composer";
import { formatStepDuration, parseDiffStat } from "./logic";
import { ProposalCard } from "./proposal-card";
import { type AgentLiveStatus, jobStateTone, jobWaitText, ProgramTile, StatusDot } from "./status";

interface TalkViewProps {
  workspaceId: string;
  projectId: string;
  node: TeamNode;
  status: AgentLiveStatus | undefined;
  canWrite: boolean;
  canManage: boolean;
  proposals: readonly AgentProposal[];
  onOpenRun: (jobId: string) => void;
}

/** Wide centered conversation view matching B-dark.png / B-light.png. */
export function TalkView({
  workspaceId,
  projectId,
  node,
  status,
  canWrite,
  canManage,
  proposals,
  onOpenRun,
}: TalkViewProps) {
  const [draft, setDraft] = useState("");
  const scrollRef = useRef<HTMLDivElement>(null);
  const contentRef = useRef<HTMLDivElement>(null);
  const messages = useTalkMessages(projectId, node.agent_id);
  const post = usePostTalkMessage(projectId, node.agent_id);
  const sendToJob = useMessageJob();
  const stop = useStopJob();

  const ordered = useMemo(() => {
    const pages = messages.data?.pages ?? [];
    return pages.flat().slice().reverse();
  }, [messages.data]);

  const stickToBottomRef = useRef(true);
  const scrolledNodeRef = useRef<string | null>(null);

  useEffect(() => {
    if (scrolledNodeRef.current !== node.id) {
      stickToBottomRef.current = true;
      scrolledNodeRef.current = null;
    }
    const el = scrollRef.current;
    if (!el) return;
    const onScroll = () => {
      const distance = el.scrollHeight - el.scrollTop - el.clientHeight;
      stickToBottomRef.current = distance <= 48;
    };
    el.addEventListener("scroll", onScroll, { passive: true });
    return () => el.removeEventListener("scroll", onScroll);
  }, [node.id]);

  // Keep pinned to the end when messages, job cards, or proposals load late unless scrolled up.
  useEffect(() => {
    const el = scrollRef.current;
    const content = contentRef.current;
    if (!el || !content || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(() => {
      if (stickToBottomRef.current) el.scrollTop = el.scrollHeight;
    });
    observer.observe(content);
    return () => observer.disconnect();
  }, []);

  useEffect(() => {
    if (messages.isPending) return;
    const el = scrollRef.current;
    if (!el) return;
    if (scrolledNodeRef.current !== node.id) {
      scrolledNodeRef.current = node.id;
      stickToBottomRef.current = true;
      el.scrollTop = el.scrollHeight;
      return;
    }
    if (stickToBottomRef.current) el.scrollTop = el.scrollHeight;
  }, [messages.isPending, node.id]);

  const activeJob =
    status?.job && (status.job.state === "running" || status.job.state === "queued")
      ? status.job
      : null;

  const handleSend = async () => {
    const body = draft.trim();
    if (!body) return;
    if (activeJob) {
      await sendToJob.mutateAsync({ id: activeJob.id, body });
    } else {
      await post.mutateAsync(body);
    }
    setDraft("");
  };

  const showProposals = node.parent_id === null ? proposals : [];

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <ScrollArea ref={scrollRef}>
        <div
          ref={contentRef}
          className="mx-auto flex w-full max-w-[640px] flex-col gap-[22px] px-6 py-5 text-[15px] leading-6 max-md:px-4"
        >
          {messages.hasNextPage && (
            <div className="flex justify-center">
              <Button
                variant="ghost"
                size="sm"
                pending={messages.isFetchingNextPage}
                onClick={() => void messages.fetchNextPage()}
              >
                {t("agents.talk.loadOlder")}
              </Button>
            </div>
          )}

          {messages.isError && (
            <ErrorState error={messages.error} onRetry={() => void messages.refetch()} />
          )}

          {!messages.isPending &&
            !messages.isError &&
            ordered.length === 0 &&
            showProposals.length === 0 && (
              <p className="py-12 text-center text-muted-foreground text-sm">
                {t("agents.empty.talk", { name: node.role })}
              </p>
            )}

          {ordered.map((message) =>
            message.author_id ? (
              <div
                key={message.id}
                className="max-w-[85%] self-end rounded-[14px] bg-muted px-3.5 py-2.5 text-[15px] leading-6"
              >
                <Markdown value={message.body} workspaceId={workspaceId} />
              </div>
            ) : (
              <div key={message.id} className="min-w-0">
                <Markdown value={message.body} workspaceId={workspaceId} />
              </div>
            ),
          )}

          {status?.job && (
            <FoldedJobSteps
              job={status.job}
              node={node}
              onOpenRun={() => {
                if (status.job) onOpenRun(status.job.id);
              }}
            />
          )}

          {showProposals.map((proposal) => (
            <ProposalCard
              key={proposal.id}
              projectId={projectId}
              proposal={proposal}
              canManage={canManage}
            />
          ))}
        </div>
      </ScrollArea>

      <div className="mx-auto w-full max-w-[640px] shrink-0 bg-background px-6 pt-3 pb-6 max-md:px-4 max-md:pb-5">
        <AgentComposer
          workspaceId={workspaceId}
          placeholder={t(
            activeJob ? "agents.composer.placeholderWorking" : "agents.composer.placeholder",
            { name: node.role },
          )}
          value={draft}
          onChange={setDraft}
          onSend={handleSend}
          pending={post.isPending || sendToJob.isPending}
          disabled={!canWrite}
          error={post.error ?? sendToJob.error}
          onStop={activeJob ? () => stop.mutate(activeJob.id) : undefined}
          stopping={stop.isPending}
        />
        <p className="mt-2 text-muted-foreground text-xs">{t("agents.talk.sharedHint")}</p>
      </div>
    </div>
  );
}

/** Live steps folded cleanly inside Talk, with a link to the full run view. */
function FoldedJobSteps({
  job,
  node,
  onOpenRun,
}: {
  job: AgentJob;
  node: TeamNode;
  onOpenRun: () => void;
}) {
  const [open, setOpen] = useState(job.state === "running");
  const stepsQuery = useJobSteps(job.id, open);
  const recent = (stepsQuery.data ?? []).slice(-3);
  const tone = jobStateTone(job.state, job.runner_away);

  return (
    <div className="overflow-hidden rounded-[14px] border bg-background">
      <div className="flex items-center gap-3 px-4 py-3">
        <ProgramTile program={job.program || node.effective_program} size={32} />
        <div className="min-w-0 flex-1 leading-5">
          <div className="truncate font-medium text-sm">
            {jobWaitText(job) || t(`agents.state.${job.state}`)}
          </div>
          <div className="truncate text-muted-foreground text-[13px]">
            {node.role}
            {job.attempt > 1 ? ` · ${t("agents.run.attempt", { count: job.attempt })}` : ""}
          </div>
        </div>
        <StatusDot tone={tone} />
        <Button
          type="button"
          variant="ghost"
          size="sm"
          onClick={() => setOpen((v) => !v)}
          aria-expanded={open}
          className="text-muted-foreground"
        >
          {open ? (
            <>
              <ChevronUp aria-hidden="true" />
              <span className="max-sm:sr-only">{t("agents.talk.hideSteps")}</span>
            </>
          ) : (
            <>
              <ChevronDown aria-hidden="true" />
              <span className="max-sm:sr-only">{t("agents.talk.showSteps")}</span>
            </>
          )}
        </Button>
      </div>
      {open && (
        <div className="border-t bg-[color-mix(in_oklab,var(--muted)_45%,var(--background))] px-4 py-2">
          {recent.length === 0 ? (
            <p className="py-1.5 text-muted-foreground text-[13px]">{t("agents.empty.steps")}</p>
          ) : (
            <ul className="grid">
              {recent.map((step) => (
                <CompactStepRow key={`${step.seq}-${step.attempt}`} step={step} />
              ))}
            </ul>
          )}
          <div className="flex justify-end pt-1">
            <Button type="button" variant="ghost" size="sm" onClick={onOpenRun}>
              {t("agents.talk.openRun")}
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}

function CompactStepRow({ step }: { step: JobStep }) {
  const diff = parseDiffStat(`${step.title} ${step.body}`);
  const meta = diff ? `+${diff.added} −${diff.removed}` : formatStepDuration(step.ms);
  const label = (step.title || step.body).replace(/\s+\+\d+\s+[-−]\d+$/, "");
  const Icon =
    step.kind === "tool"
      ? /edit|change|write|patch/i.test(step.title)
        ? Pencil
        : /run|test|pnpm|go |npm/i.test(step.title)
          ? Terminal
          : FileText
      : FileText;

  return (
    <li className="flex h-[30px] items-center gap-2.5 text-[13px]">
      <Icon aria-hidden="true" className="size-3.5 shrink-0 text-muted-foreground" />
      <span
        className={cn("min-w-0 flex-1 truncate", step.kind === "error" && "text-[var(--tag-red)]")}
      >
        {label}
      </span>
      {meta && <span className="shrink-0 text-muted-foreground text-xs tabular-nums">{meta}</span>}
    </li>
  );
}
