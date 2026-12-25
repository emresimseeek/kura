import { Bot } from "lucide-react";
import { type FormEvent, useId } from "react";
import { useAccount } from "@/api/account";
import { useAnswerQuestion } from "@/api/issues";
import { limits } from "@/api/limits";
import type { Question } from "@/api/types";
import { Markdown } from "@/components/editor";
import { RelativeTime } from "@/components/relative-time";
import { Line, Loading } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { FieldLabel } from "@/components/ui/field";
import { Skeleton } from "@/components/ui/skeleton";
import { Textarea } from "@/components/ui/textarea";
import { useDraft } from "@/hooks/use-draft";
import { t } from "@/i18n";
import { creditName } from "@/lib/credit";
import { personName } from "@/lib/person";
import { cn } from "@/lib/utils";
import type { Lookup } from "../lookup";
import { touchAnswerClass } from "../measures";

export const cardClass = "grid grid-cols-1 gap-3 rounded-lg border bg-muted/50 p-3";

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
  return (
    <section aria-labelledby={headingId} className={cardClass}>
      <div className="flex items-start gap-2 text-muted-foreground">
        <Bot aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
        <h2 id={headingId} className="min-w-0 flex-1 font-normal">
          {t("issues.question.asks", { name })}
        </h2>
        <RelativeTime value={question.created_at} className="shrink-0 text-xs leading-5" />
      </div>
      <div className="font-medium">
        <Markdown value={question.body} workspaceId={workspaceId} />
      </div>
      <ForPersonLine question={question} lookup={lookup} />
      {question.explanation && <Markdown value={question.explanation} workspaceId={workspaceId} />}
      {writable ? (
        // Another question starts with an empty field.
        <Answers key={question.id} question={question} />
      ) : (
        <ul className="grid list-disc gap-1 pl-5">
          {question.options.map((option) => (
            <li key={option}>{option}</li>
          ))}
        </ul>
      )}
    </section>
  );
}

/** The ready answers as buttons, and a field for any other. */
export function Answers({
  question: { id, options },
  onSend,
}: {
  question: Question;
  /** Runs before an answer is sent. */
  onSend?: () => void;
}) {
  const fieldId = useId();
  const answer = useAnswerQuestion();
  const [draft, setDraft, draftSent] = useDraft<string>(`answer.${id}`);
  const own = draft ?? "";
  const sending = answer.isPending ? answer.variables.answer : null;

  const send = (text: string, onSuccess: () => void) => {
    onSend?.();
    answer.mutate({ id, answer: text }, { onSuccess });
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!own.trim() || answer.isPending) return;
    send(own, () => draftSent(own));
  };

  return (
    <>
      <div className={cn("grid grid-cols-1 gap-2 pointer-coarse:gap-3", touchAnswerClass)}>
        {options.map((option) => (
          <Button
            key={option}
            variant="outline"
            // An answer can be a whole sentence, which is read like one.
            className="h-auto min-h-8 justify-start whitespace-normal py-[5px] text-start wrap-anywhere"
            disabled={answer.isPending}
            pending={sending === option}
            onClick={() => send(option, () => setDraft(null))}
          >
            {option}
          </Button>
        ))}
      </div>
      <form onSubmit={submit} className="grid grid-cols-1 gap-2">
        <FieldLabel htmlFor={fieldId}>{t("issues.question.own")}</FieldLabel>
        <div className={cn("flex items-end gap-2", touchAnswerClass)}>
          <Textarea
            id={fieldId}
            rows={1}
            className="min-h-8 min-w-0 flex-1 resize-none bg-background py-[3px] md:py-[5px]"
            maxLength={limits.answer}
            value={own}
            onChange={(event) => setDraft(event.target.value || null)}
          />
          <Button
            type="submit"
            variant="outline"
            disabled={!own.trim() || answer.isPending}
            pending={sending !== null && !options.includes(sending)}
          >
            {t("issues.question.send")}
          </Button>
        </div>
      </form>
    </>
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
