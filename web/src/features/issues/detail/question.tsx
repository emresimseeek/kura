import { useQuery } from "@tanstack/react-query";
import { Bot, Check, ChevronRight, Clock, Eye } from "lucide-react";
import { type FormEvent, Fragment, useEffect, useId, useMemo, useRef, useState } from "react";
import { useAccount } from "@/api/account";
import { isApiError } from "@/api/client";
import { useAnswerQuestion, useMarkQuestionSeen, useNoteOnQuestion } from "@/api/issues";
import { limits } from "@/api/limits";
import { membersQuery, useFindUser } from "@/api/members";
import type { Question, QuestionDelivery, QuestionReceiver, QuestionText } from "@/api/types";
import { Markdown } from "@/components/editor";
import { RelativeTime, useMinute } from "@/components/relative-time";
import { Line, Loading } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { FieldLabel } from "@/components/ui/field";
import { Skeleton } from "@/components/ui/skeleton";
import { Textarea } from "@/components/ui/textarea";
import { useDraft } from "@/hooks/use-draft";
import { useShortcut } from "@/hooks/use-shortcut";
import { t } from "@/i18n";
import { creditName } from "@/lib/credit";
import { formatDateTime, formatRelative } from "@/lib/format";
import { personName } from "@/lib/person";
import { cn } from "@/lib/utils";
import type { Lookup } from "../lookup";
import { touchAnswerClass } from "../measures";

export const cardClass = "grid min-w-0 grid-cols-1 gap-3 rounded-lg border bg-muted/50 p-3";

const knownClosedReasons = new Set<NonNullable<Question["closed_reason"]>>([
  "issue_finished",
  "issue_taken",
  "agent_stopped",
  "agent_removed",
  "imported",
]);

/** Returns explicit receiver rows when a question goes to two or more receivers. */
export function questionReceivers(
  question: Pick<Question, "receivers">,
): readonly QuestionReceiver[] {
  return question.receivers && question.receivers.length > 1 ? question.receivers : [];
}

/** Reports whether a multi-receiver question stays open until every eligible receiver answers. */
export function isWaitForAll(question: Pick<Question, "wait_for" | "receivers">): boolean {
  return question.wait_for === "all" && questionReceivers(question).length > 1;
}

/** Formats a delivery notice with its reason and next step in the active language. */
export function questionDeliveryText(delivery: QuestionDelivery, now = Date.now()): string {
  if (delivery.state === "unopened") {
    const tries = delivery.tries ?? 0;
    return tries === 1
      ? t("conversations.question.deliveryUnopenedOne")
      : t("conversations.question.deliveryUnopened", { tries });
  }
  const when =
    delivery.last_used_at !== undefined
      ? now - delivery.last_used_at < 60_000
        ? t("conversations.question.deliveryJustNow")
        : formatRelative(delivery.last_used_at, now)
      : undefined;
  if (delivery.reason === "no_connection") {
    return t("conversations.question.deliveryNoConnection");
  }
  if (delivery.reason === "no_hook") {
    if (delivery.program) {
      if (when) {
        return delivery.hook_supported
          ? t("conversations.question.deliveryNoHookWithHook", {
              program: delivery.program,
              when,
            })
          : t("conversations.question.deliveryNoHookNoSupport", {
              program: delivery.program,
              when,
            });
      }
      return delivery.hook_supported
        ? t("conversations.question.deliveryNoHookUnusedWithHook", { program: delivery.program })
        : t("conversations.question.deliveryNoHookUnusedNoSupport", { program: delivery.program });
    }
    return when
      ? t("conversations.question.deliveryNoHookUnnamedActive", { when })
      : t("conversations.question.deliveryNoHookUnnamed");
  }
  if (delivery.reason === "asleep") {
    if (delivery.program) {
      return when
        ? t("conversations.question.deliveryAsleepActive", { program: delivery.program, when })
        : t("conversations.question.deliveryAsleepUnused", { program: delivery.program });
    }
    return when
      ? t("conversations.question.deliveryAsleepUnnamedActive", { when })
      : t("conversations.question.deliveryAsleepUnnamed");
  }
  return t("conversations.question.deliveryNoSession");
}

function DeliveryNotice({
  delivery,
  className,
}: {
  delivery: QuestionDelivery;
  className?: string;
}) {
  useMinute();
  return (
    <p
      data-question-delivery={delivery.state}
      data-question-delivery-reason={delivery.reason}
      title={
        delivery.last_used_at !== undefined ? formatDateTime(delivery.last_used_at) : undefined
      }
      className={cn("min-w-0 text-muted-foreground text-xs wrap-anywhere", className)}
    >
      {questionDeliveryText(delivery)}
    </p>
  );
}

export interface QuestionPerspective {
  meId: string;
  isMulti: boolean;
  waitAll: boolean;
  myReceiver: QuestionReceiver | null;
  myAnswered: boolean;
  isOwnAgentToMe: boolean;
  isAskerSide: boolean;
  waitsForAsker: boolean;
  canAnswer: boolean;
  canAskBack: boolean;
  canAddNote: boolean;
  canNoteEnded: boolean;
  unaskedWaitAll: boolean;
  canCorrect: boolean;
  canMarkSeen: boolean;
  answerMode: "answer" | "reply";
}

/** Reports whether a question is a non-holding message from a person to a report sender. */
function isPersonReportQuestion(question: Question): boolean {
  return (
    question.kind === "question" &&
    question.issue_id !== null &&
    !question.holds &&
    !question.for_person &&
    !question.to_user_id &&
    questionReceivers(question).length === 0 &&
    !question.receivers?.length
  );
}

/** Derives what the signed-in person may see and do on a question across issues, chat, and Needs you. */
export function useQuestionPerspective(
  question: Question,
  workspaceId: string,
  writable: boolean,
): QuestionPerspective {
  const account = useAccount();
  const findUser = useFindUser(workspaceId);
  const receivers = questionReceivers(question);
  const isMulti = receivers.length > 1;
  const waitAll = isMulti && question.wait_for === "all";
  const waitsForAsker = question.state === "open" && Boolean(question.waits_for_asker);
  // Only load workspace members when an ask-back or multi-receiver ownership check matters.
  const { data: members } = useQuery({
    ...membersQuery(workspaceId),
    enabled: waitsForAsker || isMulti,
  });

  return useMemo(() => {
    const byId = new Map(members?.map((member) => [member.user.id, member.user]));
    const ownerOf = (id: string | null | undefined): string | null => {
      if (!id) return null;
      const user = byId.get(id);
      if (!user) return null;
      if (user.kind === "human") return user.id;
      if (user.owner_id) return user.owner_id;
      return user.program_of ? (byId.get(user.program_of)?.owner_id ?? null) : null;
    };

    const askerOwner = ownerOf(question.asked_by);
    const toUser = question.to_user_id ?? null;
    const myReceiver = isMulti ? (receivers.find((r) => r.user_id === account.id) ?? null) : null;
    const myAnswered = Boolean(myReceiver && myReceiver.answer !== null);
    const isOwnAgentToMe = isMulti
      ? Boolean(askerOwner && myReceiver && askerOwner === account.id)
      : Boolean(askerOwner && toUser && askerOwner === toUser && toUser === account.id);
    const isAskerSide = Boolean(askerOwner && askerOwner === account.id);
    // Match repliesForAsker on the server: when the asking agent's owner is not a receiver
    // and the newest follow-up text came from outside the asking side, sending stores a reply.
    const multiAskerReply = (() => {
      if (
        !isMulti ||
        question.state !== "open" ||
        !askerOwner ||
        receivers.some((r) => r.user_id === askerOwner) ||
        !isAskerSide ||
        !question.texts?.length
      ) {
        return false;
      }
      let latest = question.texts[0];
      if (!latest) return false;
      for (const entry of question.texts) {
        if (
          entry.created_at > latest.created_at ||
          (entry.created_at === latest.created_at && entry.id > latest.id)
        ) {
          latest = entry;
        }
      }
      return ownerOf(latest.author_id) !== askerOwner;
    })();

    const reportSenderQ = isPersonReportQuestion(question);
    let canAnswer = false;
    if (!reportSenderQ && writable && question.state === "open" && question.kind === "question") {
      if (waitAll) canAnswer = myReceiver !== null && !myAnswered;
      else if (waitsForAsker) canAnswer = isOwnAgentToMe || isAskerSide;
      // On an issue everybody who can write may answer for wait_for "one", so an absence blocks nothing.
      else if (isMulti) canAnswer = question.issue_id !== null || myReceiver !== null;
      else if (toUser && !question.issue_id) canAnswer = toUser === account.id;
      else canAnswer = true;
    }

    const answerMode: "answer" | "reply" =
      multiAskerReply || (waitsForAsker && !isOwnAgentToMe) ? "reply" : "answer";
    const canAskBack =
      canAnswer && !waitsForAsker && !multiAskerReply && Boolean(question.asked_by);
    const canAddNote =
      !reportSenderQ &&
      writable &&
      question.kind === "question" &&
      question.state === "open" &&
      waitAll &&
      myAnswered;
    const canNoteEnded =
      !reportSenderQ &&
      writable &&
      question.kind === "question" &&
      question.state !== "open" &&
      question.state !== "withdrawn" &&
      (isMulti
        ? Boolean(myReceiver) || question.issue_id !== null || isAskerSide
        : question.issue_id !== null ||
          (toUser
            ? toUser === account.id || isAskerSide
            : ownerOf(question.answered_by) === account.id || isAskerSide));
    const unaskedWaitAll =
      question.kind === "question" &&
      question.state === "open" &&
      waitAll &&
      !waitsForAsker &&
      myReceiver === null;

    const isAgent = (id: string | null | undefined) =>
      Boolean(id && (findUser(id)?.kind ?? byId.get(id)?.kind) === "agent");
    let canCorrect = false;
    if (!reportSenderQ && writable && question.kind === "question") {
      if (waitAll) {
        canCorrect =
          (question.state === "open" || question.state === "answered") &&
          Boolean(
            myReceiver &&
              myReceiver.answer !== null &&
              isAgent(myReceiver.answered_by) &&
              ownerOf(myReceiver.answered_by) === account.id,
          );
      } else if (isMulti) {
        canCorrect =
          question.state === "answered" &&
          Boolean(
            isAgent(question.answered_by) &&
              ownerOf(question.answered_by) === account.id &&
              (question.issue_id !== null || myReceiver !== null),
          );
      } else {
        canCorrect =
          question.state === "answered" &&
          Boolean(question.answered_by && findUser(question.answered_by)?.kind === "agent") &&
          (question.issue_id !== null || !toUser || toUser === account.id);
      }
    }

    const canMarkSeen =
      !reportSenderQ &&
      (isMulti
        ? writable &&
          question.state === "open" &&
          question.asked_by !== account.id &&
          myReceiver !== null &&
          myReceiver.seen_at === null
        : writable &&
          question.state === "open" &&
          !question.seen_at &&
          question.asked_by !== account.id &&
          (waitsForAsker ? canAnswer : !toUser || toUser === account.id));

    return {
      meId: account.id,
      isMulti,
      waitAll,
      myReceiver,
      myAnswered,
      isOwnAgentToMe,
      isAskerSide,
      waitsForAsker,
      canAnswer,
      canAskBack,
      canAddNote,
      canNoteEnded,
      unaskedWaitAll,
      canCorrect,
      canMarkSeen,
      answerMode,
    };
  }, [
    account.id,
    findUser,
    isMulti,
    members,
    question,
    receivers,
    waitAll,
    waitsForAsker,
    writable,
  ]);
}

/** Calls POST /questions/{id}/seen once when the question element is actually in view and the tab is visible. */
export function useQuestionSeen(
  question: Pick<Question, "id" | "state" | "seen_at" | "receivers">,
  canMarkSeen: boolean,
) {
  const [element, setElement] = useState<HTMLElement | null>(null);
  const { mutate } = useMarkQuestionSeen();
  const sentRef = useRef<string | null>(null);
  const isMulti = questionReceivers(question).length > 1;
  const alreadySeen = isMulti ? !canMarkSeen : Boolean(question.seen_at);

  useEffect(() => {
    if (!element || !canMarkSeen || question.state !== "open" || alreadySeen) return;
    let intersecting = false;
    const maybeSend = () => {
      if (!intersecting || document.visibilityState !== "visible") return;
      if (sentRef.current === question.id) return;
      sentRef.current = question.id;
      mutate(question.id);
    };
    const observer = new IntersectionObserver(
      (entries) => {
        intersecting = entries.some((entry) => entry.isIntersecting);
        maybeSend();
      },
      { threshold: 0.25 },
    );
    observer.observe(element);
    document.addEventListener("visibilitychange", maybeSend);
    return () => {
      observer.disconnect();
      document.removeEventListener("visibilitychange", maybeSend);
    };
  }, [alreadySeen, canMarkSeen, element, mutate, question.id, question.state]);

  return setElement;
}

/** Returns the shared status label for a closed or withdrawn question. */
export function closedQuestionText(question: Pick<Question, "state" | "closed_reason">): string {
  if (question.state === "withdrawn") return t("issues.question.withdrawn");
  const reason = question.closed_reason;
  if (reason && knownClosedReasons.has(reason)) {
    return t(`issues.question.closedReason.${reason}` as "issues.question.closedReason.imported");
  }
  return t("issues.question.closed");
}

function questionSummaryText(question: Question, lookup: Pick<Lookup, "user">): string {
  const receivers = questionReceivers(question);
  if (receivers.length > 1) {
    const answeredCount = receivers.filter((r) => r.answer !== null).length;
    if (question.state === "answered") {
      if (isWaitForAll(question)) {
        return answeredCount === receivers.length
          ? t("issues.question.answeredAll", { count: receivers.length })
          : t("issues.question.answeredCount", {
              answered: answeredCount,
              total: receivers.length,
            });
      }
      return t("issues.question.answeredBy", {
        name: creditName(lookup.user(question.answered_by), question.answered_name),
      });
    }
    const base = closedQuestionText(question);
    if (answeredCount > 0) {
      return `${base} · ${t("issues.question.answeredCount", {
        answered: answeredCount,
        total: receivers.length,
      })}`;
    }
    return base;
  }
  return question.state === "answered"
    ? t("issues.question.answeredBy", {
        name: creditName(lookup.user(question.answered_by), question.answered_name),
      })
    : closedQuestionText(question);
}

/** Semantic list showing each receiver of a multi-receiver question, seen/answered state, and answers. */
function QuestionReceiversList({
  question,
  workspaceId,
  lookup,
  meId,
  canCorrect = false,
  answerLayout = "default",
  correcting: controlledCorrecting,
  correctionSeed: controlledSeed,
  onCorrectingChange,
  className,
}: {
  question: Question;
  workspaceId: string;
  lookup: Pick<Lookup, "user">;
  meId?: string;
  canCorrect?: boolean;
  answerLayout?: "default" | "conversation";
  correcting?: boolean;
  correctionSeed?: string | null;
  onCorrectingChange?: (open: boolean, seed: string | null, dismissed?: boolean) => void;
  className?: string;
}) {
  const [localCorrecting, setLocalCorrecting] = useState(false);
  const [localSeed, setLocalSeed] = useState<string | null>(null);
  const receivers = questionReceivers(question);
  if (receivers.length <= 1) return null;

  const waitAll = isWaitForAll(question);
  const correcting = controlledCorrecting ?? localCorrecting;
  const correctionSeed = controlledSeed !== undefined ? controlledSeed : localSeed;
  const setCorrecting = (open: boolean, seed: string | null = null, dismissed = false) => {
    if (onCorrectingChange) {
      onCorrectingChange(open, seed, dismissed);
    } else {
      setLocalCorrecting(open);
      setLocalSeed(seed);
    }
  };

  return (
    <ul
      aria-label={t("issues.question.receiversLabel")}
      className={cn(
        "grid min-w-0 divide-y divide-border/70 border-y border-border/70 text-xs",
        className,
      )}
    >
      {receivers.map((receiver, index) => {
        const isMine = Boolean(meId && receiver.user_id === meId);
        const receiverName = receiver.user_id
          ? creditName(lookup.user(receiver.user_id), null)
          : t("common.unknownUser");
        const hasAnswer = receiver.answer !== null;
        const showAnswer = hasAnswer && (waitAll || question.state !== "open");
        const Icon = hasAnswer ? Check : receiver.seen_at ? Eye : Clock;
        const seenPart = receiver.seen_at ? (
          <>
            {receiver.seen_by
              ? t("issues.question.seenBy", {
                  name: creditName(lookup.user(receiver.seen_by), null),
                })
              : t("issues.question.seen")}
            <span className="whitespace-nowrap">
              {" · "}
              <RelativeTime short value={receiver.seen_at} className="tabular-nums" />
            </span>
          </>
        ) : null;

        const statusParts: React.ReactNode[] = [];
        if (hasAnswer) {
          statusParts.push(
            <>
              {t("issues.question.answeredBy", {
                name: creditName(lookup.user(receiver.answered_by), null),
              })}
              {receiver.answered_at !== null && (
                <span className="whitespace-nowrap">
                  {" · "}
                  <RelativeTime short value={receiver.answered_at} className="tabular-nums" />
                </span>
              )}
            </>,
          );
          if (seenPart) statusParts.push(seenPart);
        } else if (question.state === "open") {
          statusParts.push(t("issues.question.receiverWaiting"));
          if (seenPart) statusParts.push(seenPart);
        } else {
          statusParts.push(t("issues.question.receiverNotAnswered"));
          if (seenPart) statusParts.push(seenPart);
        }

        const isMyAnsweredWaitAll = waitAll && isMine && hasAnswer;
        const allowRowCorrect = isMyAnsweredWaitAll && canCorrect;
        const showRowDraft = isMyAnsweredWaitAll && question.state === "open";

        return (
          <li
            key={receiver.user_id ?? `deleted-${index}`}
            data-question-receiver={receiver.user_id ?? ""}
            data-receiver-state={
              hasAnswer
                ? "answered"
                : receiver.seen_at
                  ? "seen"
                  : question.state === "open"
                    ? "waiting"
                    : "unanswered"
            }
            className="grid min-w-0 gap-1 py-2"
          >
            <div className="flex min-w-0 items-start gap-1.5">
              <Icon
                aria-hidden="true"
                className={cn(
                  "mt-px size-3.5 shrink-0",
                  hasAnswer ? "text-foreground" : "text-muted-foreground",
                )}
              />
              <div className="flex min-w-0 flex-1 flex-wrap items-baseline gap-x-1.5 gap-y-0.5">
                <span className="min-w-0 font-medium text-foreground wrap-anywhere">
                  {receiverName}
                  {isMine && (
                    <span className="font-normal text-muted-foreground">
                      {` (${t("issues.question.receiverYou")})`}
                    </span>
                  )}
                </span>
                {statusParts.map((part, partIndex) => (
                  <span
                    // biome-ignore lint/suspicious/noArrayIndexKey: fixed receiver status parts
                    key={partIndex}
                    className="inline-flex min-w-0 max-w-full items-baseline gap-1.5 text-muted-foreground"
                  >
                    <span aria-hidden="true" className="shrink-0">
                      ·
                    </span>
                    <span className="min-w-0 wrap-anywhere">{part}</span>
                  </span>
                ))}
              </div>
            </div>
            {question.state === "open" && !hasAnswer && !receiver.seen_at && receiver.delivery && (
              <DeliveryNotice delivery={receiver.delivery} className="pl-5" />
            )}
            {showAnswer && (
              <div className="min-w-0 pl-5 text-foreground text-sm wrap-anywhere [&_p:last-child]:mb-0">
                <Markdown value={receiver.answer ?? ""} workspaceId={workspaceId} />
              </div>
            )}
            {(showRowDraft || allowRowCorrect) && (
              <div className="grid min-w-0 gap-2 pl-5 empty:hidden">
                {allowRowCorrect && correcting ? (
                  <Answers
                    key={`correct.${question.id}.${correctionSeed ?? ""}`}
                    question={question}
                    mode="correct"
                    layout={answerLayout}
                    initialText={correctionSeed ?? undefined}
                    draftKey={correctionSeed !== null ? `answer.${question.id}` : undefined}
                    onCancel={() => setCorrecting(false, null, true)}
                    onSuccess={() => setCorrecting(false, null, false)}
                  />
                ) : (
                  <>
                    {showRowDraft && (
                      <KeptDraftNotice
                        questionId={question.id}
                        canCorrect={allowRowCorrect}
                        onUseAsCorrection={
                          allowRowCorrect ? (draft) => setCorrecting(true, draft) : undefined
                        }
                      />
                    )}
                    {allowRowCorrect && (
                      <div>
                        <Button
                          type="button"
                          variant="ghost"
                          size="sm"
                          edge="start"
                          className="text-muted-foreground"
                          onClick={() => setCorrecting(true, null)}
                        >
                          {t("issues.question.correct")}
                        </Button>
                      </div>
                    )}
                  </>
                )}
              </div>
            )}
          </li>
        );
      })}
    </ul>
  );
}

/** Shared calm status line shown identically on issues, chat, and Needs you. */
export function QuestionStateLine({
  question,
  lookup,
  perspective,
  workspaceId = "",
  showReceivers = true,
  answerLayout = "default",
  className,
}: {
  question: Question;
  lookup: Pick<Lookup, "user">;
  perspective: Pick<QuestionPerspective, "waitsForAsker" | "isOwnAgentToMe" | "isAskerSide"> &
    Partial<Pick<QuestionPerspective, "meId" | "canCorrect">>;
  workspaceId?: string;
  showReceivers?: boolean;
  answerLayout?: "default" | "conversation";
  className?: string;
}) {
  const receivers = questionReceivers(question);
  const isMulti = receivers.length > 1;
  if (isMulti && question.state === "open") {
    return (
      <div data-question-state-line={question.state} className={cn("grid min-w-0", className)}>
        {showReceivers && (
          <QuestionReceiversList
            question={question}
            workspaceId={workspaceId}
            lookup={lookup}
            meId={perspective.meId}
            canCorrect={perspective.canCorrect}
            answerLayout={answerLayout}
          />
        )}
      </div>
    );
  }

  const parts: React.ReactNode[] = [];
  if (question.state === "open") {
    if (perspective.waitsForAsker) {
      parts.push(
        t(
          perspective.isOwnAgentToMe
            ? "issues.question.askedBackOwn"
            : perspective.isAskerSide
              ? "issues.question.askedBackYou"
              : "issues.question.askedBackAsker",
        ),
      );
    } else if (!question.seen_at) {
      parts.push(t("issues.question.sent"));
    }
    if (question.seen_at) {
      const seenBy = question.seen_by ? creditName(lookup.user(question.seen_by), null) : null;
      parts.push(
        <>
          {seenBy ? t("issues.question.seenBy", { name: seenBy }) : t("issues.question.seen")}
          {" · "}
          <RelativeTime short value={question.seen_at} className="tabular-nums" />
        </>,
      );
    }
  } else {
    parts.push(questionSummaryText(question, lookup));
  }

  return (
    <div className={cn("grid min-w-0 gap-2", className)}>
      <p
        data-question-state-line={question.state}
        className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 text-muted-foreground text-xs"
      >
        {parts.map((part, index) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: fixed two-part status sequence
          <Fragment key={index}>
            {index > 0 && <span aria-hidden="true">·</span>}
            <span className="min-w-0 break-words">{part}</span>
          </Fragment>
        ))}
      </p>
      {isMulti && showReceivers && (
        <QuestionReceiversList
          question={question}
          workspaceId={workspaceId}
          lookup={lookup}
          meId={perspective.meId}
          canCorrect={perspective.canCorrect}
          answerLayout={answerLayout}
        />
      )}
    </div>
  );
}

/** What was written before the question ended, and what was added afterwards. */
export function splitTexts({
  state,
  closed_at,
  texts = [],
}: Pick<Question, "state" | "closed_at" | "texts">): [QuestionText[], QuestionText[]] {
  if (state === "open" || closed_at === null) return [texts, []];
  return [
    texts.filter((entry) => entry.created_at <= closed_at),
    texts.filter((entry) => entry.created_at > closed_at),
  ];
}

/** Follow-up ask-back messages rendered in chronological order below the question. */
export function QuestionTexts({
  texts,
  workspaceId,
  lookup,
}: {
  texts?: readonly QuestionText[];
  workspaceId: string;
  lookup: Pick<Lookup, "user">;
}) {
  if (!texts || texts.length === 0) return null;
  return (
    <ol
      aria-label={t("issues.question.textsLabel")}
      className="grid min-w-0 gap-2 border-l-2 border-border pl-3"
    >
      {texts.map((item) => (
        <li key={item.id} className="grid min-w-0 gap-0.5 text-sm">
          <p className="flex min-w-0 flex-wrap items-center gap-x-1.5 text-muted-foreground text-xs">
            <span className="min-w-0 break-words font-medium text-foreground">
              {creditName(lookup.user(item.author_id), item.imported_name)}
            </span>
            <span aria-hidden="true">·</span>
            <RelativeTime short value={item.created_at} className="shrink-0 tabular-nums" />
          </p>
          <div className="min-w-0 wrap-anywhere">
            <Markdown value={item.body} workspaceId={workspaceId} />
          </div>
        </li>
      ))}
    </ol>
  );
}

/** Keeps a person's unsent text visible when a question is answered or closed from elsewhere. */
export function KeptDraftNotice({
  questionId,
  draftKey,
  canCorrect = false,
  onUseAsCorrection,
  onSendAsNote,
  sendingNote = false,
}: {
  questionId: string;
  draftKey?: string;
  canCorrect?: boolean;
  onUseAsCorrection?: (draft: string) => void;
  onSendAsNote?: (draft: string) => void;
  sendingNote?: boolean;
}) {
  const [draft, setDraft] = useDraft<string>(draftKey ?? `answer.${questionId}`);
  if (!draft?.trim()) return null;
  return (
    <div role="status" className="grid min-w-0 gap-2 border-t pt-2 text-muted-foreground text-xs">
      <p>{t("issues.question.draftKept")}</p>
      <p className="min-w-0 whitespace-pre-wrap text-foreground text-sm wrap-anywhere">{draft}</p>
      <div className="flex flex-wrap gap-2">
        {canCorrect && onUseAsCorrection && (
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => onUseAsCorrection(draft)}
          >
            {t("issues.question.useAsCorrection")}
          </Button>
        )}
        {onSendAsNote && (
          <Button
            type="button"
            variant="outline"
            size="sm"
            pending={sendingNote}
            onClick={() => onSendAsNote(draft)}
          >
            {t("issues.question.noteOnly")}
          </Button>
        )}
        <Button type="button" variant="ghost" size="sm" onClick={() => setDraft(null)}>
          {t("issues.question.discardDraft")}
        </Button>
      </div>
    </div>
  );
}

/** Shared answered/closed body with optional correction form for agent answers and kept-draft recovery. */
export function QuestionResult({
  question,
  workspaceId,
  lookup,
  perspective,
  showStateLine = true,
  showNoteDraft = true,
  answerLayout = "default",
}: {
  question: Question;
  workspaceId: string;
  lookup: Pick<Lookup, "user">;
  perspective: Pick<
    QuestionPerspective,
    "canCorrect" | "waitsForAsker" | "isOwnAgentToMe" | "isAskerSide"
  > &
    Partial<Pick<QuestionPerspective, "meId" | "canNoteEnded">>;
  showStateLine?: boolean;
  showNoteDraft?: boolean;
  answerLayout?: "default" | "conversation";
}) {
  const [correcting, setCorrecting] = useState(false);
  const [correctionSeed, setCorrectionSeed] = useState<string | null>(null);
  const [correctionDismissed, setCorrectionDismissed] = useState(false);
  const [correctionDraft] = useDraft<string>(`correction.${question.id}`);
  const [, , noteDraftSent] = useDraft<string>(`note.${question.id}`);
  const note = useNoteOnQuestion();
  const receivers = questionReceivers(question);
  const isMulti = receivers.length > 1;
  const waitAll = isWaitForAll(question);
  const hasReceiverAnswer = receivers.some((r) => r.answer !== null);
  const hasCorrectionDraft = waitAll && Boolean(correctionDraft?.trim());
  const shouldOpenCorrectionFromDraft =
    hasCorrectionDraft && perspective.canCorrect && !correctionDismissed;
  if (shouldOpenCorrectionFromDraft && !correcting) {
    setCorrecting(true);
  }
  const effectiveCorrecting = correcting && perspective.canCorrect;
  const hasMyAnsweredWaitAllRow =
    waitAll &&
    question.state === "open" &&
    receivers.some((r) => r.user_id === perspective.meId && r.answer !== null);
  const sendNote = perspective.canNoteEnded
    ? (text: string) => {
        if (note.isPending) return;
        note.mutateAsync({ id: question.id, text }).then(
          () => noteDraftSent(text),
          () => undefined,
        );
      }
    : undefined;
  const noteDraftNotice = showNoteDraft ? (
    <KeptDraftNotice
      questionId={question.id}
      draftKey={`note.${question.id}`}
      onSendAsNote={sendNote}
      sendingNote={note.isPending}
    />
  ) : null;
  const handleCorrectingChange = (open: boolean, seed: string | null, dismissed = false) => {
    setCorrecting(open);
    setCorrectionSeed(seed);
    setCorrectionDismissed(dismissed);
  };

  if (question.state === "answered") {
    if (isMulti) {
      return (
        <div className="grid min-w-0 gap-2 border-t pt-2 text-sm">
          {showStateLine && (
            <QuestionStateLine
              question={question}
              lookup={lookup}
              perspective={perspective}
              workspaceId={workspaceId}
              showReceivers={false}
              answerLayout={answerLayout}
            />
          )}
          <QuestionReceiversList
            question={question}
            workspaceId={workspaceId}
            lookup={lookup}
            meId={perspective.meId}
            canCorrect={perspective.canCorrect}
            answerLayout={answerLayout}
            correcting={waitAll ? effectiveCorrecting : undefined}
            correctionSeed={waitAll ? correctionSeed : undefined}
            onCorrectingChange={waitAll ? handleCorrectingChange : undefined}
          />
          {!hasReceiverAnswer && question.answer && (
            <div className="min-w-0 wrap-anywhere">
              <Markdown value={question.answer} workspaceId={workspaceId} />
            </div>
          )}
          {waitAll ? (
            !effectiveCorrecting && (
              <>
                <KeptDraftNotice
                  questionId={question.id}
                  canCorrect={perspective.canCorrect}
                  onUseAsCorrection={(draft) => handleCorrectingChange(true, draft, false)}
                />
                <KeptDraftNotice
                  questionId={question.id}
                  draftKey={`correction.${question.id}`}
                  canCorrect={perspective.canCorrect}
                  onUseAsCorrection={() => handleCorrectingChange(true, null, false)}
                />
              </>
            )
          ) : effectiveCorrecting ? (
            <Answers
              key={`correct.${question.id}.${correctionSeed ?? ""}`}
              question={question}
              mode="correct"
              layout={answerLayout}
              initialText={correctionSeed ?? undefined}
              draftKey={correctionSeed !== null ? `answer.${question.id}` : undefined}
              onCancel={() => {
                setCorrecting(false);
                setCorrectionSeed(null);
              }}
              onSuccess={() => {
                setCorrecting(false);
                setCorrectionSeed(null);
              }}
            />
          ) : (
            <>
              <KeptDraftNotice
                questionId={question.id}
                canCorrect={perspective.canCorrect}
                onUseAsCorrection={(draft) => {
                  setCorrectionSeed(draft);
                  setCorrecting(true);
                }}
              />
              {perspective.canCorrect && (
                <div>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    edge="start"
                    className="text-muted-foreground"
                    onClick={() => {
                      setCorrectionSeed(null);
                      setCorrecting(true);
                    }}
                  >
                    {t("issues.question.correct")}
                  </Button>
                </div>
              )}
            </>
          )}
          {noteDraftNotice}
        </div>
      );
    }

    return (
      <div className="grid min-w-0 gap-2 border-t pt-2 text-sm">
        {showStateLine && (
          <QuestionStateLine question={question} lookup={lookup} perspective={perspective} />
        )}
        <div className="min-w-0 wrap-anywhere">
          <Markdown value={question.answer ?? ""} workspaceId={workspaceId} />
        </div>
        {effectiveCorrecting ? (
          <Answers
            key={`correct.${question.id}.${correctionSeed ?? ""}`}
            question={question}
            mode="correct"
            layout={answerLayout}
            initialText={correctionSeed ?? undefined}
            draftKey={correctionSeed !== null ? `answer.${question.id}` : undefined}
            onCancel={() => {
              setCorrecting(false);
              setCorrectionSeed(null);
            }}
            onSuccess={() => {
              setCorrecting(false);
              setCorrectionSeed(null);
            }}
          />
        ) : (
          <>
            <KeptDraftNotice
              questionId={question.id}
              canCorrect={perspective.canCorrect}
              onUseAsCorrection={(draft) => {
                setCorrectionSeed(draft);
                setCorrecting(true);
              }}
            />
            {perspective.canCorrect && (
              <div>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  edge="start"
                  className="text-muted-foreground"
                  onClick={() => {
                    setCorrectionSeed(null);
                    setCorrecting(true);
                  }}
                >
                  {t("issues.question.correct")}
                </Button>
              </div>
            )}
          </>
        )}
        {noteDraftNotice}
      </div>
    );
  }

  return (
    <div className="grid min-w-0 gap-2 border-t pt-2">
      {showStateLine && (
        <QuestionStateLine
          question={question}
          lookup={lookup}
          perspective={perspective}
          workspaceId={workspaceId}
          showReceivers={false}
          answerLayout={answerLayout}
        />
      )}
      {isMulti && (
        <QuestionReceiversList
          question={question}
          workspaceId={workspaceId}
          lookup={lookup}
          meId={perspective.meId}
          canCorrect={perspective.canCorrect}
          answerLayout={answerLayout}
          correcting={waitAll ? effectiveCorrecting : undefined}
          correctionSeed={waitAll ? correctionSeed : undefined}
          onCorrectingChange={waitAll ? handleCorrectingChange : undefined}
        />
      )}
      {!hasMyAnsweredWaitAllRow && <KeptDraftNotice questionId={question.id} />}
      {waitAll && !effectiveCorrecting && (
        <KeptDraftNotice
          questionId={question.id}
          draftKey={`correction.${question.id}`}
          canCorrect={perspective.canCorrect}
          onUseAsCorrection={
            perspective.canCorrect ? () => handleCorrectingChange(true, null, false) : undefined
          }
        />
      )}
      {noteDraftNotice}
    </div>
  );
}

/** Quiet line telling whom a question or plan waits for, and who passed it on if an agent did. */
export function ForPersonLine({
  question,
  lookup,
}: {
  question: Pick<Question, "for_person" | "passed_on_by" | "to_user_id" | "wait_for" | "receivers">;
  lookup: Pick<Lookup, "user">;
}) {
  const account = useAccount();
  const receivers = questionReceivers(question);
  if (receivers.length > 1) {
    const total = receivers.length;
    const answered = receivers.filter((r) => r.answer !== null).length;
    const myRow = receivers.find((r) => r.user_id === account.id);
    let text: string;
    if (isWaitForAll(question)) {
      if (myRow && myRow.answer === null) {
        text = t("issues.question.waitAllYou", { answered, total });
      } else if (myRow) {
        text = t("issues.question.waitAllOthers", { answered, total });
      } else {
        text = t("issues.question.waitAll", { answered, total });
      }
    } else {
      text = myRow
        ? t("issues.question.waitOneYou", { count: total })
        : t("issues.question.waitOne", { count: total });
    }
    return <p className="min-w-0 text-muted-foreground text-xs wrap-anywhere">{text}</p>;
  }
  if (!question.for_person && !question.to_user_id) return null;
  const from = question.passed_on_by ? creditName(lookup.user(question.passed_on_by), null) : null;
  let text: string;
  if (question.to_user_id && question.to_user_id === account.id) {
    text = from ? t("issues.question.passedOnForYou", { from }) : t("issues.question.waitsForYou");
  } else {
    const target = question.to_user_id ? lookup.user(question.to_user_id) : undefined;
    if (target) {
      const name = personName(target);
      text = from
        ? t("issues.question.passedOnFor", { name, from })
        : t("issues.question.waitsFor", { name });
    } else {
      text = from ? t("issues.question.passedOn", { name: from }) : t("issues.question.forPerson");
    }
  }
  return <p className="text-muted-foreground text-xs">{text}</p>;
}

/** What the agent of an issue asks. It waits until a person answers here. */
export function OpenQuestion({
  question,
  lookup,
  writable,
}: {
  question: Question;
  lookup: Lookup;
  writable: boolean;
}) {
  const headingId = useId();
  const name = creditName(lookup.user(question.asked_by), question.imported_name);
  const { workspaceId } = lookup;
  const perspective = useQuestionPerspective(question, workspaceId, writable);
  const seenRef = useQuestionSeen(question, perspective.canMarkSeen);
  return (
    <section ref={seenRef} aria-labelledby={headingId} className={cardClass}>
      <div className="flex items-start gap-2 text-muted-foreground">
        <Bot aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
        <h2 id={headingId} className="min-w-0 flex-1 font-normal">
          {t("issues.question.asks", { name })}
        </h2>
        <RelativeTime value={question.created_at} className="shrink-0 text-xs leading-5" />
      </div>
      <div className="min-w-0 font-medium wrap-anywhere">
        <Markdown value={question.body} workspaceId={workspaceId} />
      </div>
      <ForPersonLine question={question} lookup={lookup} />
      <QuestionStateLine
        question={question}
        lookup={lookup}
        perspective={perspective}
        workspaceId={workspaceId}
      />
      {question.explanation && (
        <div className="min-w-0 wrap-anywhere">
          <Markdown value={question.explanation} workspaceId={workspaceId} />
        </div>
      )}
      <QuestionTexts texts={question.texts} workspaceId={workspaceId} lookup={lookup} />
      {perspective.canAnswer ? (
        // Another question starts with an empty field.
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
              {t(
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
      )}
    </section>
  );
}

/** The newest settled question on an issue, collapsed in one line like DecidedPlan. */
export function PastQuestion({
  question,
  lookup,
  writable,
}: {
  question: Question;
  lookup: Lookup;
  writable: boolean;
}) {
  const [correctionDraft] = useDraft<string>(`correction.${question.id}`);
  const [noteDraft] = useDraft<string>(`note.${question.id}`);
  const hasCorrectionDraft = isWaitForAll(question) && Boolean(correctionDraft?.trim());
  const hasNoteDraft = Boolean(noteDraft?.trim());
  const [open, setOpen] = useState(hasCorrectionDraft || hasNoteDraft);
  const textId = useId();
  const perspective = useQuestionPerspective(question, lookup.workspaceId, writable);
  const [before, after] = splitTexts(question);
  const summary = questionSummaryText(question, lookup);

  return (
    <div className="grid grid-cols-1 gap-2">
      <div className="flex min-w-0 items-center text-muted-foreground">
        <Button
          variant="ghost"
          size="sm"
          edge="start"
          className="min-w-0 shrink"
          aria-expanded={open}
          aria-controls={open ? textId : undefined}
          onClick={() => setOpen(!open)}
        >
          <ChevronRight
            aria-hidden="true"
            className={cn(
              "transition-transform duration-(--motion-menu) ease-(--motion-ease)",
              open && "rotate-90",
            )}
          />
          <span className="truncate">{summary}</span>
        </Button>
        {question.closed_at !== null && (
          <RelativeTime value={question.closed_at} className="shrink-0 text-xs" />
        )}
      </div>
      {open && (
        <div id={textId} className="grid min-w-0 gap-3">
          <div className="min-w-0 font-medium wrap-anywhere">
            <Markdown value={question.body} workspaceId={lookup.workspaceId} />
          </div>
          <QuestionTexts texts={before} workspaceId={lookup.workspaceId} lookup={lookup} />
          <QuestionResult
            question={question}
            workspaceId={lookup.workspaceId}
            lookup={lookup}
            perspective={perspective}
            showStateLine={false}
          />
          <QuestionTexts texts={after} workspaceId={lookup.workspaceId} lookup={lookup} />
        </div>
      )}
    </div>
  );
}

const optionShortcuts = [
  "answerOption1",
  "answerOption2",
  "answerOption3",
  "answerOption4",
] as const;

/** The ready answers as buttons, and a field for answering, asking back, replying, or correcting. */
export function Answers({
  question,
  mode = "answer",
  canAskBack = false,
  canNote = false,
  layout = "default",
  placeholder,
  draftKey,
  initialText,
  onSend,
  onSuccess,
  onCancel,
}: {
  question: Question;
  mode?: "answer" | "reply" | "correct";
  canAskBack?: boolean;
  /** The writer is on the asking side: a text can also be added without answering. */
  canNote?: boolean;
  layout?: "default" | "conversation";
  placeholder?: string;
  draftKey?: string;
  initialText?: string;
  /** Runs before an answer is sent. */
  onSend?: () => void;
  /** Runs after an answer succeeds. */
  onSuccess?: () => void;
  /** Closes the correction form without saving. */
  onCancel?: () => void;
}) {
  const { id, options } = question;
  const isMulti = questionReceivers(question).length > 1;
  const waitAll = isWaitForAll(question);
  const fieldId = useId();
  const answer = useAnswerQuestion();
  const note = useNoteOnQuestion();
  const resolvedDraftKey = draftKey ?? (mode === "correct" ? `correction.${id}` : `answer.${id}`);
  const [draft, setDraft, draftSent] = useDraft<string>(resolvedDraftKey);
  const own = draft ?? initialText ?? "";
  const sending = answer.isPending ? answer.variables.answer : null;
  const sendingAskBack = Boolean(answer.isPending && answer.variables.ask_back);
  const alreadyAnswered =
    answer.isError &&
    isApiError(answer.error) &&
    answer.error.status === 409 &&
    answer.error.code === "wrong_state";

  const send = (text: string, askBack: boolean, done: () => void) => {
    // On multi-receiver questions, asking back or replying keeps the question open for the sender.
    const settles = !(askBack && isMulti);
    if (settles) onSend?.();
    // The live update can take this form away before the answer arrives. The callbacks of mutate
    // would then never run, those of its promise do.
    answer.mutateAsync(askBack ? { id, answer: text, ask_back: true } : { id, answer: text }).then(
      () => {
        done();
        if (settles) onSuccess?.();
      },
      () => undefined, // The form shows the error of the mutation.
    );
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!own.trim() || answer.isPending) return;
    send(own, mode === "reply", () => draftSent(own));
  };

  const quickAllowed = layout === "conversation" && mode === "answer" && !answer.isPending;
  const pickOption = (index: number) => {
    const option = options[index];
    if (!option || !quickAllowed) return;
    send(option, false, () => setDraft(null));
  };
  useShortcut(optionShortcuts[0], () => pickOption(0), {
    enabled: quickAllowed && Boolean(options[0]),
  });
  useShortcut(optionShortcuts[1], () => pickOption(1), {
    enabled: quickAllowed && Boolean(options[1]),
  });
  useShortcut(optionShortcuts[2], () => pickOption(2), {
    enabled: quickAllowed && Boolean(options[2]),
  });
  useShortcut(optionShortcuts[3], () => pickOption(3), {
    enabled: quickAllowed && Boolean(options[3]),
  });

  const labelKey =
    mode === "reply"
      ? "issues.question.replyLabel"
      : mode === "correct"
        ? "issues.question.correctionLabel"
        : options.length > 0
          ? "issues.question.own"
          : "issues.question.answerLabel";
  const submitKey =
    mode === "reply"
      ? "issues.question.reply"
      : mode === "correct"
        ? "issues.question.saveCorrection"
        : "issues.question.send";

  if (layout === "conversation") {
    return (
      <div className="grid min-w-0 grid-cols-1 gap-2.5">
        {mode === "answer" && options.length > 0 && (
          <div className={cn("grid grid-cols-1 gap-2 pointer-coarse:gap-2.5", touchAnswerClass)}>
            {options.map((option, index) => (
              <Button
                key={option}
                variant="outline"
                className="h-auto min-h-10 w-full justify-start gap-3 whitespace-normal border-border bg-background px-3 py-2 text-start font-normal wrap-anywhere hover:bg-muted focus-visible:bg-muted dark:border-border dark:bg-background dark:hover:bg-muted dark:focus-visible:bg-muted"
                disabled={answer.isPending}
                pending={sending === option && !sendingAskBack}
                onClick={() => send(option, false, () => setDraft(null))}
              >
                {index < 4 && (
                  <span
                    aria-hidden="true"
                    className="inline-flex size-5 shrink-0 items-center justify-center rounded-sm bg-muted font-sans font-medium text-muted-foreground text-xs tabular-nums"
                  >
                    {index + 1}
                  </span>
                )}
                <span className="min-w-0 flex-1">{option}</span>
              </Button>
            ))}
          </div>
        )}
        <form onSubmit={submit} className="grid min-w-0 grid-cols-1 gap-1.5">
          <FieldLabel htmlFor={fieldId} className="sr-only">
            {t(labelKey)}
          </FieldLabel>
          <div className="flex min-w-0 flex-wrap items-center gap-2 rounded-lg border border-input bg-background px-3 py-1.5 focus-within:border-ring focus-within:ring-1 focus-within:ring-ring">
            <Textarea
              id={fieldId}
              rows={1}
              placeholder={placeholder ?? t(labelKey)}
              className="min-h-7 min-w-44 flex-1 resize-none border-0 bg-transparent px-0 py-1 shadow-none focus-visible:ring-0 dark:bg-transparent"
              maxLength={limits.answer}
              value={own}
              onChange={(event) => setDraft(event.target.value || null)}
            />
            <div className={cn("ml-auto flex shrink-0 items-center gap-1.5", touchAnswerClass)}>
              {mode === "answer" && canAskBack && (
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  className="text-muted-foreground"
                  disabled={!own.trim() || answer.isPending}
                  pending={sendingAskBack}
                  onClick={() => send(own, true, () => draftSent(own))}
                >
                  {t("issues.question.askBack")}
                </Button>
              )}
              {mode === "answer" && canNote && (
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  className="text-muted-foreground"
                  disabled={!own.trim() || answer.isPending || note.isPending}
                  pending={note.isPending}
                  onClick={() =>
                    note.mutateAsync({ id, text: own }).then(
                      () => draftSent(own),
                      () => undefined,
                    )
                  }
                >
                  {t("issues.question.noteOnly")}
                </Button>
              )}
              {mode === "correct" && onCancel && (
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  disabled={answer.isPending}
                  onClick={onCancel}
                >
                  {t("common.cancel")}
                </Button>
              )}
              <Button
                type="submit"
                size="sm"
                disabled={!own.trim() || answer.isPending}
                pending={
                  sending !== null &&
                  !sendingAskBack &&
                  (mode !== "answer" || !options.includes(sending))
                }
              >
                {t(submitKey)}
              </Button>
            </div>
          </div>
          {alreadyAnswered && (
            <p role="alert" className="text-muted-foreground text-xs">
              {t(
                waitAll ? "issues.question.alreadyAnsweredYou" : "issues.question.alreadyAnswered",
              )}
            </p>
          )}
        </form>
      </div>
    );
  }

  return (
    <>
      {mode === "answer" && options.length > 0 && (
        <div className={cn("grid grid-cols-1 gap-2 pointer-coarse:gap-3", touchAnswerClass)}>
          {options.map((option) => (
            <Button
              key={option}
              variant="outline"
              // An answer can be a whole sentence, which is read like one.
              className="h-auto min-h-8 justify-start whitespace-normal py-[5px] text-start wrap-anywhere"
              disabled={answer.isPending}
              pending={sending === option && !sendingAskBack}
              onClick={() => send(option, false, () => setDraft(null))}
            >
              {option}
            </Button>
          ))}
        </div>
      )}
      <form onSubmit={submit} className="grid grid-cols-1 gap-2">
        <FieldLabel htmlFor={fieldId}>{t(labelKey)}</FieldLabel>
        <div className={cn("flex flex-wrap items-end gap-2", touchAnswerClass)}>
          <Textarea
            id={fieldId}
            rows={1}
            className="min-h-8 min-w-56 flex-1 resize-none bg-background py-[3px] md:py-[5px]"
            maxLength={limits.answer}
            value={own}
            onChange={(event) => setDraft(event.target.value || null)}
          />
          <div className={cn("flex shrink-0 items-center gap-2", touchAnswerClass)}>
            {mode === "answer" && canAskBack && (
              <Button
                type="button"
                variant="outline"
                disabled={!own.trim() || answer.isPending}
                pending={sendingAskBack}
                onClick={() => send(own, true, () => draftSent(own))}
              >
                {t("issues.question.askBack")}
              </Button>
            )}
            {mode === "correct" && onCancel && (
              <Button type="button" variant="ghost" disabled={answer.isPending} onClick={onCancel}>
                {t("common.cancel")}
              </Button>
            )}
            <Button
              type="submit"
              variant="outline"
              disabled={!own.trim() || answer.isPending}
              pending={
                sending !== null &&
                !sendingAskBack &&
                (mode !== "answer" || !options.includes(sending))
              }
            >
              {t(submitKey)}
            </Button>
          </div>
        </div>
        {alreadyAnswered && (
          <p role="alert" className="text-muted-foreground text-xs">
            {t(waitAll ? "issues.question.alreadyAnsweredYou" : "issues.question.alreadyAnswered")}
          </p>
        )}
      </form>
    </>
  );
}

/** Adds news to a question that does not wait for the writer, or that has ended. */
export function NoteForm({ questionId }: { questionId: string }) {
  const fieldId = useId();
  const note = useNoteOnQuestion();
  const [draft, setDraft, draftSent] = useDraft<string>(`note.${questionId}`);
  const own = draft ?? "";
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!own.trim() || note.isPending) return;
    // Clear as soon as the save succeeds (before refresh runs) so a vanished question does not
    // keep already-sent text. Text typed while the request ran stays, as does text on failure.
    note
      .mutateAsync({ id: questionId, text: own, onSaved: () => draftSent(own) })
      .catch(() => undefined);
  };
  return (
    <form
      onSubmit={submit}
      className="flex min-w-0 flex-wrap items-center gap-2 rounded-lg border border-input bg-background px-3 py-1.5 focus-within:border-ring focus-within:ring-1 focus-within:ring-ring"
    >
      <FieldLabel htmlFor={fieldId} className="sr-only">
        {t("issues.question.noteLabel")}
      </FieldLabel>
      <Textarea
        id={fieldId}
        rows={1}
        placeholder={t("issues.question.noteLabel")}
        className="min-h-7 min-w-44 flex-1 resize-none border-0 bg-transparent px-0 py-1 shadow-none focus-visible:ring-0 dark:bg-transparent"
        maxLength={limits.answer}
        value={own}
        onChange={(event) => setDraft(event.target.value || null)}
      />
      <div className={cn("ml-auto flex shrink-0 items-center", touchAnswerClass)}>
        <Button type="submit" size="sm" disabled={!own.trim()} pending={note.isPending}>
          {t("issues.question.note")}
        </Button>
      </div>
    </form>
  );
}

/** Stands for the question while only the lists are known, which say no more than that there is one. */
export function OpenQuestionSkeleton() {
  return (
    <Loading className={cardClass}>
      <Line width="40%" />
      <Line width="70%" />
      <div className="grid grid-cols-1 gap-2">
        <Skeleton className="h-8" />
        <Skeleton className="h-8" />
      </div>
      <div className="grid grid-cols-1 gap-2">
        <Line width="25%" />
        <Skeleton className="h-8" />
      </div>
    </Loading>
  );
}
