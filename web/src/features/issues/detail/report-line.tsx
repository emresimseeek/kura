import { Flag } from "lucide-react";
import { type FormEvent, useEffect, useId, useRef, useState } from "react";
import { useAccount } from "@/api/account";
import { limits } from "@/api/limits";
import { useAskReportSender, useWithdrawReportQuestion } from "@/api/reports";
import type { IssueDetail, IssueReportQuestion } from "@/api/types";
import { FormError } from "@/components/error-state";
import { RelativeTime } from "@/components/relative-time";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Textarea } from "@/components/ui/textarea";
import { useDraft } from "@/hooks/use-draft";
import { t } from "@/i18n";
import { personName } from "@/lib/person";
import type { Lookup } from "../lookup";

/** Who sent a report to Kura and when, with a way to write to the sender without stopping the agent. */
export function ReportLine({
  issue,
  lookup,
  editable = false,
}: {
  issue: IssueDetail;
  lookup?: Lookup;
  editable?: boolean;
}) {
  const report = issue.report;
  const [open, setOpen] = useState(false);
  const [savedBody, setSavedBody, bodySent] = useDraft<string>(`report-question.${issue.id}`);
  const body = savedBody ?? "";
  const [tried, setTried] = useState(false);
  const ask = useAskReportSender();
  const inputRef = useRef<HTMLTextAreaElement>(null);
  const inputId = useId();
  const hintId = `${inputId}-hint`;
  const errorId = `${inputId}-error`;

  useEffect(() => {
    if (open) inputRef.current?.focus();
  }, [open]);

  if (!report) return null;

  const canAsk =
    editable &&
    issue.resolved_at === null &&
    issue.archived_at === null &&
    issue.deleted_at === null;
  const openQuestions = report.open_questions ?? [];
  const validationError = tried && !body.trim() ? t("common.required") : undefined;

  const updateBody = (value: string) => {
    if (ask.isError) ask.reset();
    setSavedBody(value ? value : null);
  };

  const close = () => {
    setOpen(false);
    setTried(false);
  };

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setTried(true);
    const cleanBody = body.trim();
    if (!cleanBody) {
      inputRef.current?.focus();
      return;
    }
    const submitted = savedBody;
    try {
      await ask.mutateAsync({ issueId: issue.id, body: cleanBody });
      if (submitted !== null) bodySent(submitted);
      setTried(false);
      setOpen(false);
    } catch {
      // FormError displays the failure in place while preserving the typed message.
    }
  };

  return (
    <div className="grid min-w-0 gap-2">
      <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-muted-foreground">
        <Flag aria-hidden="true" className="size-3.5 shrink-0" />
        <span className="min-w-0 wrap-anywhere">
          {t("issues.report.by", { name: report.sender_name || t("common.unknownUser") })}
        </span>
        <span className="inline-flex shrink-0 items-center gap-x-2">
          <span aria-hidden="true">·</span>
          <span>{t(`issues.report.kind.${report.kind}`)}</span>
        </span>
        <span className="inline-flex shrink-0 items-center gap-x-2">
          <span aria-hidden="true">·</span>
          <RelativeTime short value={report.created_at} className="tabular-nums" />
        </span>
        {canAsk && !open && (
          <Button
            type="button"
            variant="link"
            size="sm"
            className="h-auto px-1 py-0 text-foreground pointer-coarse:relative pointer-coarse:after:absolute pointer-coarse:after:inset-x-0 pointer-coarse:after:-inset-y-2"
            aria-expanded={open}
            onClick={() => setOpen(true)}
          >
            {t("issues.report.ask")}
          </Button>
        )}
      </div>

      {canAsk && open && (
        <form
          onSubmit={(event) => void handleSubmit(event)}
          onKeyDown={(event) => {
            if (event.key === "Escape") {
              event.stopPropagation();
              close();
            }
          }}
          className="grid min-w-0 gap-2 rounded-lg border bg-muted/50 p-3"
        >
          <Field data-invalid={Boolean(validationError)}>
            <FieldLabel htmlFor={inputId}>{t("issues.report.askLabel")}</FieldLabel>
            <Textarea
              ref={inputRef}
              id={inputId}
              rows={3}
              maxLength={limits.question}
              placeholder={t("issues.report.askPlaceholder")}
              className="bg-background"
              aria-invalid={Boolean(validationError)}
              aria-describedby={validationError ? `${hintId} ${errorId}` : hintId}
              value={body}
              onChange={(event) => updateBody(event.target.value)}
            />
            <FieldDescription id={hintId}>{t("issues.report.askHint")}</FieldDescription>
            {validationError && <FieldError id={errorId}>{validationError}</FieldError>}
          </Field>
          <FormError error={ask.error} />
          <div className="flex flex-wrap items-center justify-end gap-2">
            <Button type="button" variant="outline" size="sm" onClick={close}>
              {t("issues.report.askCancel")}
            </Button>
            <Button type="submit" size="sm" pending={ask.isPending}>
              {t("issues.report.askSubmit")}
            </Button>
          </div>
        </form>
      )}

      {openQuestions.length > 0 && (
        <ul className="grid min-w-0 gap-2">
          {openQuestions.map((question) => (
            <OpenReportQuestionItem
              key={question.id}
              question={question}
              lookup={lookup}
              canEdit={canAsk}
            />
          ))}
        </ul>
      )}
    </div>
  );
}

function OpenReportQuestionItem({
  question,
  lookup,
  canEdit,
}: {
  question: IssueReportQuestion;
  lookup?: Lookup;
  canEdit: boolean;
}) {
  const account = useAccount();
  const canWithdraw = canEdit && question.asked_by === account.id;
  const withdraw = useWithdrawReportQuestion();
  const asker = question.asked_by ? lookup?.user(question.asked_by) : null;
  const askerName = asker ? personName(asker) : t("common.unknownUser");

  return (
    <li className="grid min-w-0 gap-1.5 rounded-lg border bg-muted/50 p-3">
      <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
        <p className="flex min-w-0 flex-wrap items-center gap-x-1.5 text-muted-foreground text-xs">
          <span className="min-w-0 wrap-anywhere">
            {t("issues.report.waiting", { name: askerName })}
          </span>
          <span aria-hidden="true">·</span>
          <RelativeTime short value={question.created_at} className="shrink-0 tabular-nums" />
        </p>
        {canWithdraw && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            edge="end"
            className="ms-auto"
            pending={withdraw.isPending}
            onClick={() => withdraw.mutate(question.id)}
          >
            {t("issues.report.withdraw")}
          </Button>
        )}
      </div>
      <p className="min-w-0 whitespace-pre-wrap text-sm wrap-anywhere">{question.body}</p>
      <FormError error={withdraw.error} />
    </li>
  );
}
