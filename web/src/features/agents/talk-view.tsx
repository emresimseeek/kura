import { useEffect, useMemo, useRef, useState } from "react";
import {
  useMarkTalkRead,
  useMessageJob,
  usePostTalkMessage,
  useStopJob,
  useTalkMessages,
} from "@/api/runners";
import type { AgentJob, AgentProposal, TalkWaiter, TeamNode } from "@/api/types";
import { ErrorState } from "@/components/error-state";
import { ScrollArea } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { AgentComposer } from "./composer";
import { ProposalCard } from "./proposal-card";
import { isTalkJobOpen, TalkLiveLine } from "./talk-live-line";
import { TalkMessageItem } from "./talk-message";
import { useStickToEnd } from "./use-stick-to-end";

interface TalkViewProps {
  workspaceId: string;
  slug: string;
  projectId: string;
  node: TeamNode;
  talkJob: AgentJob | null;
  waitingFor?: readonly TalkWaiter[];
  unread?: boolean;
  talkUpdatedAt?: number;
  highlightQuestionId?: string;
  canWrite: boolean;
  canManage: boolean;
  proposals: readonly AgentProposal[];
  onOpenRun: (jobId: string) => void;
}

/** Wide centered conversation view matching B-dark.png / B-light.png. */
export function TalkView({
  workspaceId,
  slug,
  projectId,
  node,
  talkJob,
  waitingFor = [],
  unread = false,
  talkUpdatedAt,
  highlightQuestionId,
  canWrite,
  canManage,
  proposals,
  onOpenRun,
}: TalkViewProps) {
  const [draft, setDraft] = useState("");
  const scrollRef = useRef<HTMLDivElement>(null);
  const contentRef = useRef<HTMLDivElement>(null);
  const markedRef = useRef<string | null>(null);
  const scrolledQuestionRef = useRef<string | null>(null);
  const autoPagedRef = useRef<{ key: string; count: number }>({ key: "", count: 0 });
  const messages = useTalkMessages(projectId, node.agent_id);
  const post = usePostTalkMessage(projectId, node.agent_id);
  const { mutate: markTalkRead } = useMarkTalkRead(projectId, node.agent_id);
  const sendToJob = useMessageJob();
  const stop = useStopJob();

  const ordered = useMemo(() => {
    const pages = messages.data?.pages ?? [];
    return pages.flat().slice().reverse();
  }, [messages.data]);

  useStickToEnd(scrollRef, contentRef, node.id, !highlightQuestionId);

  useEffect(() => {
    if (!unread) {
      markedRef.current = null;
      return;
    }
    const key = `${projectId}:${node.agent_id}:${talkUpdatedAt ?? 0}`;
    const send = () => {
      if (typeof document !== "undefined" && document.visibilityState === "hidden") return;
      if (markedRef.current === key) return;
      markedRef.current = key;
      markTalkRead();
    };
    send();
    document.addEventListener("visibilitychange", send);
    return () => document.removeEventListener("visibilitychange", send);
  }, [unread, projectId, node.agent_id, talkUpdatedAt, markTalkRead]);

  const hasHighlightedQuestion = Boolean(
    highlightQuestionId && ordered.some((msg) => msg.question?.id === highlightQuestionId),
  );

  useEffect(() => {
    if (!highlightQuestionId || messages.isPending) return;
    const targetKey = `${node.agent_id}:${highlightQuestionId}`;
    if (hasHighlightedQuestion) {
      if (scrolledQuestionRef.current === targetKey) return;
      const el = contentRef.current?.querySelector(
        `[data-talk-question-id="${CSS.escape(highlightQuestionId)}"]`,
      );
      if (el instanceof HTMLElement) {
        scrolledQuestionRef.current = targetKey;
        el.scrollIntoView?.({ block: "center" });
      }
      return;
    }
    if (autoPagedRef.current.key !== targetKey) {
      autoPagedRef.current = { key: targetKey, count: 0 };
    }
    if (messages.hasNextPage && !messages.isFetchingNextPage && autoPagedRef.current.count < 5) {
      autoPagedRef.current.count += 1;
      void messages.fetchNextPage();
    }
  }, [
    node.agent_id,
    highlightQuestionId,
    hasHighlightedQuestion,
    messages.isPending,
    messages.hasNextPage,
    messages.isFetchingNextPage,
    messages.fetchNextPage,
  ]);

  const activeJob = isTalkJobOpen(talkJob) ? talkJob : null;
  const sending = post.isPending || sendToJob.isPending;

  const handleSend = async () => {
    const sent = draft;
    const body = sent.trim();
    if (!body) return;
    if (activeJob) {
      await sendToJob.mutateAsync({ id: activeJob.id, body });
    } else {
      await post.mutateAsync(body);
    }
    setDraft((current) => (current === sent ? "" : current));
  };

  const showProposals = node.parent_id === null ? proposals : [];
  const isEmpty =
    !messages.isPending &&
    !messages.isError &&
    !activeJob &&
    !sending &&
    waitingFor.length === 0 &&
    ordered.length === 0 &&
    showProposals.length === 0;

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <ScrollArea ref={scrollRef}>
        <div
          ref={contentRef}
          className={cn(
            "flex w-full flex-col gap-[22px] px-(--gutter) py-5 text-[15px] leading-6",
            isEmpty ? "my-auto" : "mt-auto",
          )}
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

          {isEmpty && (
            <p className="py-12 text-center text-muted-foreground text-sm">
              {t("agents.empty.talk", { name: node.role })}
            </p>
          )}

          {ordered.map((message) => (
            <TalkMessageItem
              key={message.id}
              message={message}
              slug={slug}
              workspaceId={workspaceId}
              writable={canWrite}
              highlighted={Boolean(
                highlightQuestionId && message.question?.id === highlightQuestionId,
              )}
            />
          ))}

          <TalkLiveLine
            workspaceId={workspaceId}
            job={activeJob}
            sending={sending}
            waitingFor={waitingFor}
            onStop={activeJob ? () => stop.mutate(activeJob.id) : undefined}
            stopping={stop.isPending}
            onOpenRun={onOpenRun}
          />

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

      {node.has_setup && (
        <div className="w-full shrink-0 bg-background px-(--gutter) pt-3 pb-(--gutter)">
          <AgentComposer
            workspaceId={workspaceId}
            placeholder={t(
              activeJob ? "agents.composer.placeholderWorking" : "agents.composer.placeholder",
              { name: node.role },
            )}
            value={draft}
            onChange={setDraft}
            onSend={handleSend}
            pending={sending}
            disabled={!canWrite}
            error={post.error ?? sendToJob.error}
          />
          <p className="mt-2 text-muted-foreground text-xs">{t("agents.talk.sharedHint")}</p>
        </div>
      )}
    </div>
  );
}
