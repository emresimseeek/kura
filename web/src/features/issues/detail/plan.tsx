import { Bot, ChevronRight } from "lucide-react";
import { type FormEvent, useEffect, useId, useRef, useState } from "react";
import { useDecidePlan } from "@/api/agents";
import { limits } from "@/api/limits";
import type { Question } from "@/api/types";
import { Markdown } from "@/components/editor";
import { RelativeTime } from "@/components/relative-time";
import { Button } from "@/components/ui/button";
import { FieldLabel } from "@/components/ui/field";
import { Textarea } from "@/components/ui/textarea";
import { useDraft } from "@/hooks/use-draft";
import { t } from "@/i18n";
import { creditName } from "@/lib/credit";
import { cn } from "@/lib/utils";
import type { Lookup } from "../lookup";
import { touchAnswerClass } from "../measures";
import { type Edges, foldHeight } from "./fold";
import { cardClass, ForPersonLine } from "./question";

/** What an agent wants to do. It does not go on before a person approves it here. */
export function OpenPlan({
  plan,
  lookup,
  writable,
}: {
  plan: Question;
  lookup: Lookup;
  writable: boolean;
}) {
  const headingId = useId();
  const name = creditName(lookup.user(plan.asked_by), plan.imported_name);
  return (
    <section aria-labelledby={headingId} className={cardClass}>
      <div className="flex items-start gap-2 text-muted-foreground">
        <Bot aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
        <h2 id={headingId} className="min-w-0 flex-1 font-normal">
          {writable ? t("issues.plan.waits") : t("issues.plan.waitsOf", { name })}
        </h2>
        <RelativeTime value={plan.created_at} className="shrink-0 text-xs leading-5" />
      </div>
      {/* A new plan starts folded and with an empty field. */}
      <ForPersonLine question={plan} lookup={lookup} />
      <PlanText key={`text.${plan.id}`} text={plan.body} workspaceId={lookup.workspaceId} />
      {writable && <PlanDecision key={plan.id} plan={plan} />}
    </section>
  );
}

/** The height in pixels of what is folded, where headings, tables or code are higher than lines. */
const foldLimit = 384;

/** Where the lines of text are, from the top of the box. */
function linesOf(box: HTMLElement): Edges[] {
  const { top } = box.getBoundingClientRect();
  const texts = document.createTreeWalker(box, NodeFilter.SHOW_TEXT);
  const range = document.createRange();
  const lines: Edges[] = [];
  while (texts.nextNode()) {
    range.selectNodeContents(texts.currentNode);
    for (const line of range.getClientRects()) {
      lines.push({ top: line.top - top, bottom: line.bottom - top });
    }
  }
  return lines;
}

/** Folded beyond twelve lines. */
export function PlanText({ text, workspaceId }: { text: string; workspaceId: string }) {
  const box = useRef<HTMLDivElement>(null);
  const [all, setAll] = useState(false);
  const [long, setLong] = useState(false);
  const [height, setHeight] = useState(foldLimit);
  useEffect(() => {
    const element = box.current;
    if (!element || all) return;
    const isLong = () => element.scrollHeight > element.clientHeight + 1;
    const measure = () => {
      setHeight(foldHeight(linesOf(element), foldLimit));
      setLong(isLong());
    };
    // A link in the folded part would have the focus where nobody sees it.
    const unfold = () => isLong() && setAll(true);
    // The width decides how many lines there are.
    const observer = new ResizeObserver(measure);
    for (const part of [element, ...element.children]) observer.observe(part);
    element.addEventListener("focusin", unfold);
    measure();
    return () => {
      observer.disconnect();
      element.removeEventListener("focusin", unfold);
    };
  }, [all]);

  return (
    <div className="grid grid-cols-1 gap-1">
      <div
        ref={box}
        className={cn(!all && "line-clamp-12")}
        style={{ maxHeight: all ? undefined : height }}
      >
        <Markdown value={text} workspaceId={workspaceId} />
      </div>
      {long && (
        <Button
          type="button"
          variant="ghost"
          size="sm"
          edge="start"
          className="w-fit text-muted-foreground"
          aria-expanded={all}
          onClick={() => setAll(!all)}
        >
          {all ? t("issues.plan.showLess") : t("issues.plan.showAll")}
        </Button>
      )}
    </div>
  );
}

/** Approve, or send back with a word on what to change. */
export function PlanDecision({
  plan: { id },
  onSend,
  onSuccess,
}: {
  plan: Question;
  /** Runs before the decision is sent. */
  onSend?: () => void;
  /** Runs after the decision succeeds. */
  onSuccess?: () => void;
}) {
  const fieldId = useId();
  const decide = useDecidePlan();
  const [draft, setDraft, draftSent] = useDraft<string>(`plan.${id}`);
  // Words from before are shown again, but only a click takes the focus there.
  const [form, setForm] = useState<"kept" | "opened" | null>(draft ? "kept" : null);
  const text = draft ?? "";
  const approving = decide.isPending && decide.variables.approve;

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!text.trim() || decide.isPending) return;
    onSend?.();
    // As for an answer: the live update can take this form away before the promise settles.
    decide.mutateAsync({ id, approve: false, text }).then(
      () => {
        draftSent(text);
        onSuccess?.();
      },
      () => undefined, // The form shows the error of the mutation.
    );
  };

  return (
    <>
      <div className={cn("flex gap-2 pointer-coarse:gap-3", touchAnswerClass)}>
        <Button
          disabled={decide.isPending}
          pending={approving}
          onClick={() => {
            onSend?.();
            // Words in the open field go along. Folded away they were dropped.
            const words = form && text.trim() ? text : undefined;
            decide.mutateAsync({ id, approve: true, text: words }).then(
              () => {
                setDraft(null);
                onSuccess?.();
              },
              () => undefined,
            );
          }}
        >
          {t("issues.plan.approve")}
        </Button>
        <Button
          variant="outline"
          aria-expanded={form !== null}
          disabled={decide.isPending}
          onClick={() => setForm(form ? null : "opened")}
        >
          {t("issues.plan.sendBack")}
        </Button>
      </div>
      {form && (
        <form onSubmit={submit} className="grid grid-cols-1 gap-2">
          <FieldLabel htmlFor={fieldId}>{t("issues.plan.change")}</FieldLabel>
          <div className={cn("flex items-end gap-2", touchAnswerClass)}>
            <Textarea
              id={fieldId}
              rows={1}
              required
              autoFocus={form === "opened"}
              className="min-h-8 min-w-0 flex-1 resize-none bg-background py-[3px] md:py-[5px]"
              maxLength={limits.answer}
              value={text}
              onChange={(event) => setDraft(event.target.value || null)}
            />
            <Button
              type="submit"
              variant="outline"
              disabled={!text.trim() || decide.isPending}
              pending={decide.isPending && !approving}
            >
              {t("issues.plan.send")}
            </Button>
          </div>
        </form>
      )}
    </>
  );
}

/** The newest plan once a person has decided, in one line that opens. */
export function DecidedPlan({ plan, lookup }: { plan: Question; lookup: Lookup }) {
  const [open, setOpen] = useState(false);
  const textId = useId();
  const name = creditName(lookup.user(plan.answered_by), plan.answered_name);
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
          <span className="truncate">
            {t(plan.approved ? "issues.plan.approvedBy" : "issues.plan.sentBackBy", { name })}
          </span>
        </Button>
        {plan.closed_at !== null && (
          <RelativeTime value={plan.closed_at} className="shrink-0 text-xs" />
        )}
      </div>
      {open && (
        <div id={textId} className="grid gap-2">
          <Markdown value={plan.body} workspaceId={lookup.workspaceId} />
          {plan.answer && (
            <div className="border-t pt-2 text-muted-foreground text-sm">
              <Markdown value={plan.answer} workspaceId={lookup.workspaceId} />
            </div>
          )}
        </div>
      )}
    </div>
  );
}
