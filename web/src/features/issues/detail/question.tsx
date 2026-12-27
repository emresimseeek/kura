import { useQuery } from "@tanstack/react-query";
import { Bot, ChevronRight } from "lucide-react";
import { type FormEvent, Fragment, useEffect, useId, useMemo, useRef, useState } from "react";
import { useAccount } from "@/api/account";
import { isApiError } from "@/api/client";
import { useAnswerQuestion, useMarkQuestionSeen, useNoteOnQuestion } from "@/api/issues";
import { limits } from "@/api/limits";
import { membersQuery, useFindUser } from "@/api/members";
import type { Question, QuestionText } from "@/api/types";
import { Markdown } from "@/components/editor";
import { RelativeTime } from "@/components/relative-time";
import { Line, Loading } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { FieldLabel } from "@/components/ui/field";
import { Skeleton } from "@/components/ui/skeleton";
import { Textarea } from "@/components/ui/textarea";
import { useDraft } from "@/hooks/use-draft";
import { useShortcut } from "@/hooks/use-shortcut";
import { t } from "@/i18n";
import { creditName } from "@/lib/credit";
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

export interface QuestionPerspective {
  isOwnAgentToMe: boolean;
  isAskerSide: boolean;
  waitsForAsker: boolean;
  canAnswer: boolean;
  canAskBack: boolean;
  canCorrect: boolean;
  canMarkSeen: boolean;
  answerMode: "answer" | "reply";
}

/** Derives what the signed-in person may see and do on a question across issues, chat, and Needs you. */
export function useQuestionPerspective(
  question: Question,
  workspaceId: string,
  writable: boolean,
): QuestionPerspective {
  const account = useAccount();
  const findUser = useFindUser(workspaceId);
  const waitsForAsker = question.state === "open" && Boolean(question.waits_for_asker);
  // Only load workspace members when a question is asked back and the asker's owner matters.
  const { data: members } = useQuery({ ...membersQuery(workspaceId), enabled: waitsForAsker });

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
    const isOwnAgentToMe = Boolean(
      askerOwner && toUser && askerOwner === toUser && toUser === account.id,
    );
    const isAskerSide = Boolean(askerOwner && askerOwner === account.id);

    let canAnswer = false;
    if (writable && question.state === "open" && question.kind === "question") {
      if (waitsForAsker) canAnswer = isOwnAgentToMe || isAskerSide;
      // On an issue everybody who can write may answer, so that an absence blocks nothing.
      else if (toUser && !question.issue_id) canAnswer = toUser === account.id;
      else canAnswer = true;
    }

    const answerMode: "answer" | "reply" = waitsForAsker && !isOwnAgentToMe ? "reply" : "answer";
    const canAskBack = canAnswer && !waitsForAsker && Boolean(question.asked_by);
    const canCorrect =
      writable &&
      question.kind === "question" &&
      question.state === "answered" &&
      Boolean(question.answered_by && findUser(question.answered_by)?.kind === "agent") &&
      (question.issue_id !== null || !toUser || toUser === account.id);
    const canMarkSeen =
      writable &&
      question.state === "open" &&
      !question.seen_at &&
      question.asked_by !== account.id &&
      (waitsForAsker ? canAnswer : !toUser || toUser === account.id);

    return {
      isOwnAgentToMe,
      isAskerSide,
      waitsForAsker,
      canAnswer,
      canAskBack,
      canCorrect,
      canMarkSeen,
      answerMode,
    };
  }, [account.id, findUser, members, question, waitsForAsker, writable]);
}

/** Calls POST /questions/{id}/seen once when the question element is actually in view and the tab is visible. */
export function useQuestionSeen(
  question: Pick<Question, "id" | "state" | "seen_at">,
  canMarkSeen: boolean,
) {
  const [element, setElement] = useState<HTMLElement | null>(null);
  const { mutate } = useMarkQuestionSeen();
  const sentRef = useRef<string | null>(null);

  useEffect(() => {
    if (!element || !canMarkSeen || question.state !== "open" || question.seen_at) return;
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
  }, [canMarkSeen, element, mutate, question.id, question.seen_at, question.state]);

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

/** Shared calm status line shown identically on issues, chat, and Needs you. */
export function QuestionStateLine({
  question,
  lookup,
  perspective,
  className,
}: {
  question: Question;
  lookup: Pick<Lookup, "user">;
  perspective: Pick<QuestionPerspective, "waitsForAsker" | "isOwnAgentToMe" | "isAskerSide">;
  className?: string;
}) {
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
  } else if (question.state === "answered") {
    parts.push(
      t("issues.question.answeredBy", {
        name: creditName(lookup.user(question.answered_by), question.answered_name),
      }),
    );
  } else {
    parts.push(closedQuestionText(question));
  }

  return (
    <p
      data-question-state-line={question.state}
      className={cn(
        "flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 text-muted-foreground text-xs",
        className,
      )}
    >
      {parts.map((part, index) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: fixed two-part status sequence
        <Fragment key={index}>
          {index > 0 && <span aria-hidden="true">·</span>}
          <span className="min-w-0 break-words">{part}</span>
        </Fragment>
      ))}
    </p>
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
  canCorrect = false,
  onUseAsCorrection,
}: {
  questionId: string;
  canCorrect?: boolean;
  onUseAsCorrection?: (draft: string) => void;
}) {
  const [draft, setDraft] = useDraft<string>(`answer.${questionId}`);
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
  answerLayout = "default",
}: {
  question: Question;
  workspaceId: string;
  lookup: Pick<Lookup, "user">;
  perspective: Pick<
    QuestionPerspective,
    "canCorrect" | "waitsForAsker" | "isOwnAgentToMe" | "isAskerSide"
  >;
  showStateLine?: boolean;
  answerLayout?: "default" | "conversation";
}) {
  const [correcting, setCorrecting] = useState(false);
  const [correctionSeed, setCorrectionSeed] = useState<string | null>(null);

  if (question.state === "answered") {
    return (
      <div className="grid min-w-0 gap-2 border-t pt-2 text-sm">
        {showStateLine && (
          <QuestionStateLine question={question} lookup={lookup} perspective={perspective} />
        )}
        <div className="min-w-0 wrap-anywhere">
          <Markdown value={question.answer ?? ""} workspaceId={workspaceId} />
        </div>
        {correcting ? (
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
      </div>
    );
  }

  return (
    <div className="grid min-w-0 gap-2 border-t pt-2">
      {showStateLine && (
        <QuestionStateLine question={question} lookup={lookup} perspective={perspective} />
      )}
      <KeptDraftNotice questionId={question.id} />
    </div>
  );
}

/** Quiet line telling whom a question or plan waits for, and who passed it on if an agent did. */
export function ForPersonLine({
  question,
  lookup,
}: {
  question: Pick<Question, "for_person" | "passed_on_by" | "to_user_id">;
  lookup: Pick<Lookup, "user">;
}) {
  const account = useAccount();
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
      <QuestionStateLine question={question} lookup={lookup} perspective={perspective} />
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
      ) : !perspective.waitsForAsker && question.options.length > 0 ? (
        <ul className="grid list-disc gap-1 pl-5">
          {question.options.map((option) => (
            <li key={option} className="wrap-anywhere">
              {option}
            </li>
          ))}
        </ul>
      ) : null}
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
  const [open, setOpen] = useState(false);
  const textId = useId();
  const perspective = useQuestionPerspective(question, lookup.workspaceId, writable);
  const [before, after] = splitTexts(question);
  const summary =
    question.state === "answered"
      ? t("issues.question.answeredBy", {
          name: creditName(lookup.user(question.answered_by), question.answered_name),
        })
      : closedQuestionText(question);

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
  question: { id, options },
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
    onSend?.();
    // The live update can take this form away before the answer arrives. The callbacks of mutate
    // would then never run, those of its promise do.
    answer.mutateAsync(askBack ? { id, answer: text, ask_back: true } : { id, answer: text }).then(
      () => {
        done();
        onSuccess?.();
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
              {t("issues.question.alreadyAnswered")}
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
            {t("issues.question.alreadyAnswered")}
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
    // The text stays when it could not be sent.
    note.mutateAsync({ id: questionId, text: own }).then(
      () => draftSent(own),
      () => undefined,
    );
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
