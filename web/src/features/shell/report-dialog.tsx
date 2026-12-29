import { type FormEvent, useId, useRef, useState } from "react";
import { isApiError } from "@/api/client";
import { limits } from "@/api/limits";
import { useAnswerKuraReport, useCreateKuraReport, useKuraReports } from "@/api/reports";
import type { ReportKind, ReportQuestion, UserReport } from "@/api/types";
import { ErrorState, FormError } from "@/components/error-state";
import { RelativeTime } from "@/components/relative-time";
import { Line, Loading } from "@/components/skeletons";
import { TextAreaField, TextField } from "@/components/text-field";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldError, FieldLabel } from "@/components/ui/field";
import { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group";
import { Textarea } from "@/components/ui/textarea";
import { useDraft } from "@/hooks/use-draft";
import { t } from "@/i18n";
import { formatDateTime } from "@/lib/format";
import { useWorkspace } from "./scope";

interface ReportDraft {
  kind: ReportKind;
  title: string;
  body: string;
}

const emptyDraft: ReportDraft = { kind: "missing", title: "", body: "" };

interface ReportDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

export default function ReportDialog({ open, onOpenChange }: ReportDialogProps) {
  const workspace = useWorkspace();
  const [savedDraft, setSavedDraft, draftSent] = useDraft<ReportDraft>("kura-report");
  const draft = savedDraft ?? emptyDraft;
  const create = useCreateKuraReport();
  const reports = useKuraReports(open);
  const [sentCode, setSentCode] = useState<string | null>(null);
  const [tried, setTried] = useState(false);
  const titleRef = useRef<HTMLInputElement>(null);
  const missingId = useId();
  const brokenId = useId();

  const updateDraft = (patch: Partial<ReportDraft>) => {
    if (create.isError) create.reset();
    if (sentCode !== null) setSentCode(null);
    const next = { ...draft, ...patch };
    if (!next.title && !next.body && next.kind === emptyDraft.kind) setSavedDraft(null);
    else setSavedDraft(next);
  };

  const rateLimitedMessage = (() => {
    if (!isApiError(create.error, "rate_limited") || !create.error.detail) return undefined;
    const match = /after (\S+)$/.exec(create.error.detail);
    const when = match?.[1] ? Date.parse(match[1]) : Number.NaN;
    return Number.isFinite(when)
      ? t("common.report.rateLimited", { time: formatDateTime(when) })
      : create.error.detail;
  })();

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setTried(true);
    const cleanTitle = draft.title.trim();
    if (!cleanTitle) {
      titleRef.current?.focus();
      return;
    }
    const submitted = savedDraft;
    try {
      const created = await create.mutateAsync({
        kind: draft.kind,
        title: cleanTitle,
        body: draft.body.trim(),
        workspace_id: workspace.id,
      });
      if (submitted) draftSent(submitted);
      setTried(false);
      setSentCode(created.code);
    } catch {
      // FormError displays the failure while preserving the draft.
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{t("common.report.title")}</DialogTitle>
          <DialogDescription>{t("common.report.description")}</DialogDescription>
        </DialogHeader>
        <DialogBody className="gap-5">
          <form onSubmit={(event) => void handleSubmit(event)} className="grid gap-4">
            <fieldset className="grid gap-2">
              <legend className="mb-1 font-medium text-sm">{t("common.report.kind")}</legend>
              <RadioGroup
                value={draft.kind}
                onValueChange={(value) => updateDraft({ kind: value as ReportKind })}
                className="flex flex-wrap gap-x-6 gap-y-2"
              >
                <div className="flex items-center gap-2">
                  <RadioGroupItem id={missingId} value="missing" />
                  <label htmlFor={missingId}>{t("common.report.kind.missing")}</label>
                </div>
                <div className="flex items-center gap-2">
                  <RadioGroupItem id={brokenId} value="broken" />
                  <label htmlFor={brokenId}>{t("common.report.kind.broken")}</label>
                </div>
              </RadioGroup>
            </fieldset>
            <TextField
              ref={titleRef}
              label={t("common.report.field.title")}
              placeholder={t("common.report.field.titlePlaceholder")}
              maxLength={limits.title}
              value={draft.title}
              error={tried && !draft.title.trim() ? t("common.required") : undefined}
              onChange={(event) => updateDraft({ title: event.target.value })}
            />
            <TextAreaField
              label={t("common.report.field.body")}
              placeholder={t("common.report.field.bodyPlaceholder")}
              rows={4}
              value={draft.body}
              onChange={(event) => updateDraft({ body: event.target.value })}
            />
            <FormError
              error={create.error}
              messages={rateLimitedMessage ? { rate_limited: rateLimitedMessage } : undefined}
            />
            <div className="flex flex-wrap items-center justify-between gap-3">
              {sentCode ? (
                <p role="status" className="text-muted-foreground text-sm">
                  {t("common.report.sent", { code: sentCode })}
                </p>
              ) : (
                <span />
              )}
              <Button type="submit" pending={create.isPending}>
                {t("common.report.submit")}
              </Button>
            </div>
          </form>

          <section className="grid gap-3 border-t pt-4">
            <h3 className="font-medium text-sm">{t("common.report.mine")}</h3>
            {reports.isPending && (
              <Loading className="divide-y rounded-lg border">
                <div className="grid gap-2 px-3 py-2.5">
                  <Line small width="35%" />
                  <Line width="75%" />
                </div>
                <div className="grid gap-2 px-3 py-2.5">
                  <Line small width="30%" />
                  <Line width="60%" />
                </div>
              </Loading>
            )}
            {reports.isError && (
              <ErrorState
                error={reports.error}
                onRetry={() => void reports.refetch()}
                className="py-6"
              />
            )}
            {reports.data && reports.data.length === 0 && (
              <p className="text-muted-foreground text-sm">{t("common.report.empty")}</p>
            )}
            {reports.data && reports.data.length > 0 && (
              <ul className="divide-y rounded-lg border">
                {reports.data.map((report) => (
                  <ReportRow key={report.number} report={report} />
                ))}
              </ul>
            )}
          </section>
        </DialogBody>
      </DialogContent>
    </Dialog>
  );
}

function ReportRow({ report }: { report: UserReport }) {
  const [answered, setAnswered] = useState(false);
  const questions: ReportQuestion[] =
    report.open_questions && report.open_questions.length > 0
      ? report.open_questions
      : report.open_question
        ? [{ id: "", body: report.open_question, created_at: report.updated_at }]
        : [];

  const badge = (() => {
    switch (report.state) {
      case "released":
        return (
          <Badge variant="default">
            {t("common.report.state.released", { version: report.version })}
          </Badge>
        );
      case "in_progress":
        return <Badge variant="outline">{t("common.report.state.in_progress")}</Badge>;
      case "done":
        return <Badge variant="outline">{t("common.report.state.done")}</Badge>;
      case "declined":
        return <Badge variant="secondary">{t("common.report.state.declined")}</Badge>;
      default:
        return <Badge variant="secondary">{t("common.report.state.received")}</Badge>;
    }
  })();

  return (
    <li className="grid min-w-0 gap-1.5 px-3 py-2.5">
      <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
        <span className="shrink-0 font-medium text-muted-foreground text-xs tabular-nums">
          {report.code}
        </span>
        <span className="shrink-0 text-muted-foreground text-xs">
          {t(`common.report.kindShort.${report.kind}`)}
        </span>
        {badge}
        <RelativeTime
          short
          value={report.created_at}
          className="ml-auto shrink-0 text-muted-foreground text-xs tabular-nums"
        />
      </div>
      <p className="min-w-0 font-medium text-sm wrap-anywhere">{report.title}</p>
      {report.reason && (
        <p className="min-w-0 text-muted-foreground text-xs wrap-anywhere">
          {t("common.report.reason", { reason: report.reason })}
        </p>
      )}
      {answered && (
        <p role="status" className="text-muted-foreground text-xs">
          {t("common.report.answerSent")}
        </p>
      )}
      {questions.map((question) => (
        <ReportQuestionCard
          key={question.id || "legacy"}
          reportNumber={report.number}
          question={question}
          onAnswered={() => setAnswered(true)}
          onEdit={() => {
            if (answered) setAnswered(false);
          }}
        />
      ))}
    </li>
  );
}

function ReportQuestionCard({
  reportNumber,
  question,
  onAnswered,
  onEdit,
}: {
  reportNumber: number;
  question: ReportQuestion;
  onAnswered: () => void;
  onEdit: () => void;
}) {
  const draftKey = question.id
    ? `kura-report-answer-${reportNumber}-${question.id}`
    : `kura-report-answer-${reportNumber}`;
  const [savedAnswer, setSavedAnswer, answerSent] = useDraft<string>(draftKey);
  const answer = savedAnswer ?? "";
  const sendAnswer = useAnswerKuraReport();
  const [tried, setTried] = useState(false);
  const answerRef = useRef<HTMLTextAreaElement>(null);
  const answerId = useId();
  const errorId = `${answerId}-error`;
  const validationError = tried && !answer.trim() ? t("common.required") : undefined;

  const updateAnswer = (value: string) => {
    if (sendAnswer.isError) sendAnswer.reset();
    onEdit();
    setSavedAnswer(value ? value : null);
  };

  const handleAnswer = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setTried(true);
    const cleanAnswer = answer.trim();
    if (!cleanAnswer) {
      answerRef.current?.focus();
      return;
    }
    const submitted = savedAnswer;
    try {
      await sendAnswer.mutateAsync({
        number: reportNumber,
        answer: cleanAnswer,
        question_id: question.id || undefined,
      });
      if (submitted !== null) answerSent(submitted);
      setTried(false);
      onAnswered();
    } catch {
      // FormError displays the failure in place while preserving the draft.
    }
  };

  return (
    <div
      data-report-question={question.id || undefined}
      className="mt-1 grid min-w-0 gap-2 rounded-md border bg-muted/50 p-3"
    >
      <p className="font-medium text-muted-foreground text-xs">{t("common.report.question")}</p>
      <p className="min-w-0 whitespace-pre-wrap text-sm wrap-anywhere">{question.body}</p>
      <form onSubmit={(event) => void handleAnswer(event)} className="grid gap-2 pt-1">
        <Field data-invalid={Boolean(validationError)}>
          <FieldLabel htmlFor={answerId}>{t("common.report.answerLabel")}</FieldLabel>
          <Textarea
            ref={answerRef}
            id={answerId}
            rows={2}
            maxLength={limits.answer}
            placeholder={t("common.report.answerPlaceholder")}
            className="bg-background"
            aria-invalid={Boolean(validationError)}
            aria-describedby={validationError ? errorId : undefined}
            value={answer}
            onChange={(event) => updateAnswer(event.target.value)}
          />
          {validationError && <FieldError id={errorId}>{validationError}</FieldError>}
        </Field>
        <FormError
          error={sendAnswer.error}
          messages={{ wrong_state: t("common.report.noOpenQuestion") }}
        />
        <div className="flex flex-wrap items-center justify-end gap-2">
          <Button type="submit" size="sm" pending={sendAnswer.isPending}>
            {t("common.report.answerSubmit")}
          </Button>
        </div>
      </form>
    </div>
  );
}
