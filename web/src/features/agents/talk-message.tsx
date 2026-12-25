import { Link } from "@tanstack/react-router";
import { Reply } from "lucide-react";
import type { TalkMessage, TalkNoAnswerReason } from "@/api/types";
import { Markdown } from "@/components/editor";
import { t as defaultT } from "@/i18n";
import { cn } from "@/lib/utils";
import { StatusDot } from "./status";

type TranslateFn = typeof defaultT;

const knownNoAnswerReasons = new Set<TalkNoAnswerReason>([
  "paused",
  "no_runner",
  "runner_away",
  "job_ended",
  "timeout",
]);

/** Builds the localized calm line for a no_answer entry from its structured reason. */
export function noAnswerText(
  message: Pick<TalkMessage, "agent_name" | "reason">,
  translate: TranslateFn = defaultT,
): string {
  const name = message.agent_name || translate("common.agent");
  if (message.reason && knownNoAnswerReasons.has(message.reason)) {
    const reason = translate(
      `agents.talk.noAnswerReason.${message.reason}` as "agents.talk.noAnswerReason.paused",
    );
    return translate("agents.talk.noAnswer", { name, reason });
  }
  return translate("agents.talk.noAnswerUnknown", { name });
}

interface TalkMessageItemProps {
  message: TalkMessage;
  slug: string;
  workspaceId: string;
  compact?: boolean;
}

/** Renders a talk message by kind: person bubble, chat agent text, agent answer, or no-answer line. */
export function TalkMessageItem({
  message,
  slug,
  workspaceId,
  compact = false,
}: TalkMessageItemProps) {
  const bodySize = compact ? "text-sm leading-5" : "text-[15px] leading-6";
  const issueLink = message.issue_key ? (
    <Link
      to="/w/$slug/issue/$key"
      params={{ slug, key: message.issue_key }}
      className="shrink-0 text-muted-foreground tabular-nums underline-offset-4 hover:text-foreground hover:underline"
    >
      {message.issue_key}
    </Link>
  ) : null;

  switch (message.kind) {
    case "message":
      return (
        <div
          data-talk-message-kind="message"
          className={cn(
            "min-w-0 max-w-[85%] self-end rounded-[14px] bg-muted px-3.5",
            compact ? "py-2" : "py-2.5 text-[15px] leading-6",
          )}
        >
          <Markdown value={message.body} workspaceId={workspaceId} />
        </div>
      );

    case "agent_answer": {
      const name = message.agent_name || defaultT("common.agent");
      return (
        <article
          data-talk-message-kind="agent_answer"
          className="min-w-0 rounded-[12px] border bg-[color-mix(in_oklab,var(--muted)_35%,var(--background))] px-3.5 py-2.5"
        >
          <header className="mb-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-[13px] leading-5">
            <span className="inline-flex min-w-0 items-center gap-1.5 font-medium text-foreground">
              <Reply aria-hidden="true" className="size-3.5 shrink-0 text-muted-foreground" />
              <span className="min-w-0 break-words">{name}</span>
            </span>
            {issueLink}
            {message.late && (
              <span className="rounded-md bg-muted px-1.5 py-0.5 text-muted-foreground text-xs leading-4">
                {defaultT("agents.talk.lateAnswer")}
              </span>
            )}
          </header>
          <div className={cn("min-w-0", bodySize)}>
            <Markdown value={message.body} workspaceId={workspaceId} />
          </div>
        </article>
      );
    }

    case "no_answer":
      return (
        <div
          data-talk-message-kind="no_answer"
          className="flex min-w-0 items-start gap-2 text-muted-foreground text-[13px] leading-5"
        >
          <StatusDot tone="idle" className="mt-[6.5px]" />
          <span className="min-w-0 break-words">
            {noAnswerText(message)}
            {issueLink && <> {issueLink}</>}
          </span>
        </div>
      );

    default:
      return (
        <div data-talk-message-kind="answer" className="min-w-0 max-w-full">
          <Markdown value={message.body} workspaceId={workspaceId} />
        </div>
      );
  }
}
