import { useEffect, useMemo, useRef, useState } from "react";
import { useMessageJob, usePostTalkMessage, useStopJob, useTalkMessages } from "@/api/runners";
import type { AgentJob, AgentProposal, TeamNode } from "@/api/types";
import { Markdown } from "@/components/editor";
import { ErrorState } from "@/components/error-state";
import { ScrollArea } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { AgentComposer } from "./composer";
import { ProposalCard } from "./proposal-card";
import { isTalkJobOpen, TalkLiveLine } from "./talk-live-line";

interface TalkViewProps {
  workspaceId: string;
  projectId: string;
  node: TeamNode;
  talkJob: AgentJob | null;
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
  talkJob,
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

  // Keep pinned to the end when messages, live line, or proposals load late unless scrolled up.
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

  const activeJob = isTalkJobOpen(talkJob) ? talkJob : null;
  const sending = post.isPending || sendToJob.isPending;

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
            !activeJob &&
            !sending &&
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
                className="min-w-0 max-w-[85%] self-end rounded-[14px] bg-muted px-3.5 py-2.5 text-[15px] leading-6"
              >
                <Markdown value={message.body} workspaceId={workspaceId} />
              </div>
            ) : (
              <div key={message.id} className="min-w-0">
                <Markdown value={message.body} workspaceId={workspaceId} />
              </div>
            ),
          )}

          <TalkLiveLine
            workspaceId={workspaceId}
            job={activeJob}
            sending={sending}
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
          pending={sending}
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
