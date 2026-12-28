import { Link } from "@tanstack/react-router";
import { Bot, Reply } from "lucide-react";
import { useId } from "react";
import { useFindUser } from "@/api/members";
import type { Question, TalkMessage, TalkNoAnswerReason } from "@/api/types";
import { Markdown } from "@/components/editor";
import { RelativeTime } from "@/components/relative-time";
import { PlanDecision, PlanText } from "@/features/issues/detail/plan";
import {
  Answers,
  cardClass,
  ForPersonLine,
  NoteForm,
  QuestionResult,
  QuestionStateLine,
  QuestionTexts,
  splitTexts,
  useQuestionPerspective,
  useQuestionSeen,
} from "@/features/issues/detail/question";
import { t as defaultT } from "@/i18n";
import { creditName } from "@/lib/credit";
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
  writable?: boolean;
  highlighted?: boolean;
}

/** Renders a talk message by kind: person bubble, chat agent text, agent answer, question, plan, or no-answer line. */
export function TalkMessageItem({
  message,
  slug,
  workspaceId,
  compact = false,
  writable = false,
  highlighted = false,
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

    case "question":
    case "plan":
      if (!message.question) return null;
      return (
        <TalkQuestionItem
          question={message.question}
          agentName={message.agent_name}
          issueLink={issueLink}
          workspaceId={workspaceId}
          writable={writable}
          highlighted={highlighted}
        />
      );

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

function TalkQuestionItem({
  question,
  agentName,
  issueLink,
  workspaceId,
  writable,
  highlighted,
}: {
  question: Question;
  agentName?: string;
  issueLink: React.ReactNode;
  workspaceId: string;
  writable: boolean;
  highlighted: boolean;
}) {
  const headingId = useId();
  const findUser = useFindUser(workspaceId);
  const asker = agentName || creditName(findUser(question.asked_by), question.imported_name);
  const isPlan = question.kind === "plan";
  const open = question.state === "open";
  const forPersonLookup = { user: findUser };
  const answeredBy = creditName(findUser(question.answered_by), question.answered_name);
  const [before, after] = splitTexts(question);
  const perspective = useQuestionPerspective(question, workspaceId, writable);
  const seenRef = useQuestionSeen(question, perspective.canMarkSeen);
  const frameClass = cn(
    open ? cardClass : "grid min-w-0 grid-cols-1 gap-2 rounded-lg border px-3.5 py-2.5",
    highlighted && "ring-2 ring-ring",
  );

  if (isPlan) {
    const title = open
      ? defaultT("issues.plan.waitsOf", { name: asker })
      : question.state === "answered"
        ? defaultT(question.approved ? "issues.plan.approvedBy" : "issues.plan.sentBackBy", {
            name: answeredBy,
          })
        : defaultT(
            question.state === "withdrawn" ? "agents.talk.planWithdrawn" : "agents.talk.planClosed",
          );
    return (
      <section
        ref={seenRef}
        id={`talk-question-${question.id}`}
        aria-labelledby={headingId}
        data-talk-message-kind="plan"
        data-talk-question-id={question.id}
        data-talk-question-state={question.state}
        className={frameClass}
      >
        <div className="flex flex-wrap items-start gap-x-2 gap-y-1 text-muted-foreground text-[13px] leading-5">
          <Bot aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
          <h3 id={headingId} className="min-w-0 flex-1 font-normal">
            {title}
          </h3>
          {issueLink}
          <RelativeTime
            value={open ? question.created_at : (question.closed_at ?? question.created_at)}
            className="shrink-0 text-xs leading-5"
          />
        </div>
        {open && <ForPersonLine question={question} lookup={forPersonLookup} />}
        <PlanText key={`text.${question.id}`} text={question.body} workspaceId={workspaceId} />
        {open && writable && <PlanDecision key={question.id} plan={question} />}
        {!open && question.state === "answered" && question.answer && (
          <div className="border-t pt-2 text-muted-foreground text-sm">
            <Markdown value={question.answer} workspaceId={workspaceId} />
          </div>
        )}
      </section>
    );
  }

  return (
    <section
      ref={seenRef}
      id={`talk-question-${question.id}`}
      aria-labelledby={headingId}
      data-talk-message-kind="question"
      data-talk-question-id={question.id}
      data-talk-question-state={question.state}
      className={frameClass}
    >
      <div className="flex flex-wrap items-start gap-x-2 gap-y-1 text-muted-foreground text-[13px] leading-5">
        <Bot aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
        <h3 id={headingId} className="min-w-0 flex-1 font-normal">
          {defaultT(open ? "issues.question.asks" : "agents.talk.questionAsked", { name: asker })}
        </h3>
        {issueLink}
        <RelativeTime
          value={open ? question.created_at : (question.closed_at ?? question.created_at)}
          className="shrink-0 text-xs leading-5"
        />
      </div>
      <div className="min-w-0 font-medium wrap-anywhere">
        <Markdown value={question.body} workspaceId={workspaceId} />
      </div>
      {open && <ForPersonLine question={question} lookup={forPersonLookup} />}
      {open && (
        <QuestionStateLine
          question={question}
          lookup={forPersonLookup}
          perspective={perspective}
          workspaceId={workspaceId}
        />
      )}
      {open && question.explanation && (
        <div className="min-w-0 wrap-anywhere">
          <Markdown value={question.explanation} workspaceId={workspaceId} />
        </div>
      )}
      <QuestionTexts texts={before} workspaceId={workspaceId} lookup={forPersonLookup} />
      {open ? (
        perspective.canAnswer ? (
          <Answers
            key={question.id}
            question={question}
            mode={perspective.answerMode}
            canAskBack={perspective.canAskBack}
          />
        ) : perspective.canAddNote ? (
          <NoteForm key={question.id} questionId={question.id} />
        ) : (
          <>
            {perspective.unaskedWaitAll && (
              <p className="text-muted-foreground text-xs">
                {defaultT(
                  question.issue_id
                    ? "issues.question.waitAllNotAskedIssue"
                    : "issues.question.waitAllNotAsked",
                )}
              </p>
            )}
            {!perspective.waitsForAsker && question.options.length > 0 && (
              <ul className="grid list-disc gap-1 pl-5">
                {question.options.map((option) => (
                  <li key={option} className="wrap-anywhere">
                    {option}
                  </li>
                ))}
              </ul>
            )}
          </>
        )
      ) : (
        <QuestionResult
          question={question}
          workspaceId={workspaceId}
          lookup={forPersonLookup}
          perspective={perspective}
        />
      )}
      <QuestionTexts texts={after} workspaceId={workspaceId} lookup={forPersonLookup} />
    </section>
  );
}
