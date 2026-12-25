import { useQuery } from "@tanstack/react-query";
import { type FormEvent, type ReactNode, useId, useMemo, useState } from "react";
import { isApiError } from "@/api/client";
import { type Completion, isUnmet, type Refused } from "@/api/completion";
import { useAttach } from "@/api/discussion";
import { issueQuery } from "@/api/issues";
import { useProjectDetail } from "@/api/projects";
import { useProjectStandards } from "@/api/standards";
import type { IssueInput, PageInput, ProjectDetail, Standard, StandardMissing } from "@/api/types";
import { pageQuery, useTemplates } from "@/api/wiki";
import { Editor, Markdown } from "@/components/editor";
import { ErrorState, FormError } from "@/components/error-state";
import { PriorityIcon } from "@/components/issue-icons";
import { FormSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { UserPicker } from "@/components/user-picker";
import { ChoiceButton } from "@/features/issues/choice-button";
import { FieldInput } from "@/features/issues/detail/field-input";
import { BoxedContext, readNumber } from "@/features/issues/detail/parts";
import { type Lookup, useLookup } from "@/features/issues/lookup";
import { LabelPicker, PriorityPicker } from "@/features/issues/property-pickers";
import { type When, whenChange, whenOf } from "@/features/issues/when";
import { WhenField } from "@/features/issues/when-field";
import { useWorkspace } from "@/features/shell";
import { type TextChange, useDraft } from "@/hooks/use-draft";
import { t } from "@/i18n";
import { markErrorShown } from "@/lib/errors";
import { personName } from "@/lib/person";
import { DoneGaps, ReasonField } from "./before-done";
import { missingName } from "./checklist";
import { isFilled } from "./fields";
import {
  checkedSection,
  fillSection,
  missingSections,
  noStandard,
  openBoxes,
  sectionKey,
} from "./sections";

interface CompleteDialogProps {
  completion: Completion;
  /** Which of several this one is. */
  step: number;
  count: number;
  /** Why the one before went on without everything. */
  reason: string;
  onReason: (reason: string) => void;
  onDone: () => Promise<void>;
  onSkip: () => void;
  onCancel: () => void;
}

/** Says what a standard misses, takes it, and sends the refused change again. */
export default function CompleteDialog({ completion, ...props }: CompleteDialogProps) {
  const { refused, missing, later } = completion;
  const [pending, setPending] = useState(false);
  const sending = { pending, setPending };
  return (
    <Dialog open onOpenChange={(open) => !open && !pending && props.onCancel()}>
      {/* A click beside it would throw away what was typed. */}
      <DialogContent className="sm:max-w-xl" onInteractOutside={(event) => event.preventDefault()}>
        {refused.kind === "issue" ? (
          <CompleteIssue
            key={`${refused.id}/${props.step}`}
            refused={refused}
            missing={missing}
            later={later}
            {...sending}
            {...props}
          />
        ) : (
          <CompletePage
            key={`${refused.id}/${props.step}`}
            refused={refused}
            missing={missing}
            {...sending}
            {...props}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}

/** A change that is on its way cannot be cancelled. */
interface Sending {
  pending: boolean;
  setPending: (pending: boolean) => void;
}

interface PartProps<Kind extends Refused["kind"]>
  extends Omit<CompleteDialogProps, "completion">,
    Sending {
  refused: Extract<Refused, { kind: Kind }>;
  missing: StandardMissing[];
  later?: boolean;
}

/**
 * The text that the missing sections are added to: the one on its way to the server, or else the
 * unsaved one of this browser, or else the saved one.
 */
function useBaseText(
  kind: Refused["kind"],
  id: string,
  sent: string | undefined,
  saved: { text: string; revision: number } | undefined,
) {
  const [draft, setDraft] = useDraft<TextChange>(`${kind}.${id}`);
  const usable = sent === undefined && draft?.revision === saved?.revision;
  const unsaved = usable ? draft?.text : undefined;
  return {
    text: sent ?? unsaved ?? saved?.text ?? "",
    fromDraft: unsaved !== undefined && unsaved !== saved?.text,
    /** The unsaved text was saved as well. A title that was typed stays unsaved. */
    settle: () => {
      if (unsaved === undefined || !saved) return;
      const title = draft?.title;
      setDraft(title === undefined ? null : { title, revision: saved.revision + 1 });
    },
  };
}

function CompleteIssue({ refused, ...props }: PartProps<"issue">) {
  const workspace = useWorkspace();
  const { id, change = {} } = refused;
  const query = useQuery({ ...issueQuery(workspace.id, id), refetchOnMount: "always" });
  // Saving needs the current revision, which an older answer may not have.
  const issue = query.isFetchedAfterMount ? query.data : undefined;
  const project = useProjectDetail(issue?.project_id);
  const standards = useProjectStandards(issue?.project_id);
  const base = useBaseText(
    "issue",
    id,
    change.description,
    issue && {
      text: issue.description,
      revision: issue.revision,
    },
  );
  const upload = useAttach({ kind: "issue", id });
  const projects = useMemo(() => (project.data ? [project.data] : []), [project.data]);
  const lookup = useLookup(workspace.id, projects);
  const [values, setValues] = useState<IssueInput>({});

  const failed = query.isError ? query : project.isError ? project : null;
  if (failed) return <Failed error={failed.error} onRetry={() => void failed.refetch()} />;
  if (!issue || !project.data || standards.isPending) return <Waiting />;

  const typeId = change.type_id ?? issue.type_id;
  const status = project.data.statuses.find((item) => item.id === change.status_id);
  const assignee = lookup.user(change.assignee_id ?? null);
  const purpose = status
    ? t("standards.complete.forStatus", { status: status.name })
    : assignee
      ? t("standards.complete.forAgent", { name: personName(assignee) })
      : t(
          change.description === undefined
            ? "standards.complete.forOther"
            : "standards.complete.forText",
        );

  return (
    <CompleteForm
      {...props}
      draftName={`complete.issue.${id}`}
      onStale={() => void query.refetch()}
      title={t(props.later ? "standards.complete.due" : "standards.complete.issue", {
        key: issue.key,
      })}
      finishTitle={t("standards.done.title", { key: issue.key })}
      subject={issue.title}
      purpose={props.later ? t("standards.complete.forDue") : purpose}
      standard={standards.data?.find((item) => item.type_id === typeId) ?? noStandard}
      base={base}
      upload={upload}
      project={project.data}
      isFilled={(name) => isFilled(name, values)}
      renderField={(name) => (
        <GapField
          name={name}
          project={project.data}
          lookup={lookup}
          saved={whenOf({ ...issue, ...change })}
          values={values}
          onChange={(next) => setValues((now) => ({ ...now, ...next }))}
        />
      )}
      send={(text, done_reason) =>
        refused.send({
          ...values,
          ...(done_reason && { done_reason }),
          ...(text !== undefined && {
            description: text,
            revision: change.revision ?? issue.revision,
          }),
        })
      }
    />
  );
}

function CompletePage({ refused, ...props }: PartProps<"page">) {
  const workspace = useWorkspace();
  const { id, change = {} } = refused;
  const query = useQuery({ ...pageQuery(id), refetchOnMount: "always" });
  const page = query.isFetchedAfterMount ? query.data : undefined;
  const templates = useTemplates(workspace.id);
  const base = useBaseText(
    "page",
    id,
    change.body,
    page && {
      text: page.body,
      revision: page.revision,
    },
  );
  const upload = useAttach({ kind: "page", id });

  if (query.isError) return <Failed error={query.error} onRetry={() => void query.refetch()} />;
  if (!page || templates.isPending) return <Waiting />;

  const template = templates.data?.find((item) => item.id === page.template_id);
  const send = (text: string | undefined) => {
    const filled: PageInput =
      text === undefined ? {} : { body: text, revision: change.revision ?? page.revision };
    return refused.send(filled);
  };
  return (
    <CompleteForm
      {...props}
      draftName={`complete.page.${id}`}
      onStale={() => void query.refetch()}
      title={t("standards.complete.page")}
      subject={change.title ?? page.title}
      purpose={t(
        change.state === "published"
          ? "standards.complete.forPublish"
          : "standards.complete.forText",
      )}
      standard={template ? { ...noStandard, ...template, fields: [] } : noStandard}
      base={base}
      upload={upload}
      isFilled={() => true}
      renderField={() => null}
      send={send}
    />
  );
}

function Head({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <DialogHeader>
      <DialogTitle>{title}</DialogTitle>
      <DialogDescription asChild>
        <div className="grid gap-1">{children}</div>
      </DialogDescription>
    </DialogHeader>
  );
}

function Waiting() {
  return (
    <>
      <Head title={t("standards.complete.forOther")} />
      <FormSkeleton />
    </>
  );
}

function Failed(props: { error: unknown; onRetry: () => void }) {
  return (
    <>
      <Head title={t("standards.complete.forOther")} />
      <ErrorState {...props} />
    </>
  );
}

interface CompleteFormProps extends Omit<CompleteDialogProps, "completion">, Sending {
  missing: StandardMissing[];
  /** What was changed is saved already. */
  later?: boolean;
  /** Keeps the sections that were written when the dialog is closed. */
  draftName: string;
  /** Someone else saved a newer version. */
  onStale: () => void;
  title: string;
  /** Instead of the title when an issue lacks something before it is done. */
  finishTitle?: string;
  /** The title of the issue or page. */
  subject: string;
  /** What happens once everything is filled in. */
  purpose: string;
  standard: Standard;
  base: ReturnType<typeof useBaseText>;
  upload: (file: File) => Promise<{ url: string; name: string }>;
  project?: ProjectDetail;
  isFilled: (field: string) => boolean;
  renderField: (field: string) => ReactNode;
  /** The text is undefined when the saved one stays, the reason when nothing is left out. */
  send: (text: string | undefined, reason: string | undefined) => Promise<unknown>;
}

function CompleteForm({
  missing: first,
  later,
  draftName,
  onStale,
  pending,
  setPending,
  title,
  finishTitle,
  subject,
  purpose,
  standard: asked,
  base,
  upload,
  project,
  isFilled,
  renderField,
  send,
  step,
  count,
  reason: reasonBefore,
  onReason,
  onDone,
  onSkip,
  onCancel,
}: CompleteFormProps) {
  const workspace = useWorkspace();
  const [missing, setMissing] = useState(first);
  const [draft, setDraft] = useDraft<Record<string, string>>(draftName);
  const texts = draft ?? {};
  const [tried, setTried] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [reason, setReason] = useState(reasonBefore);
  /** Everything else is there, and the issue is about to be done. */
  const finishing = missing.some((item) => item.kind === "done");
  const checked = checkedSection(base.text, asked, t("standards.done.heading"));
  const standard = finishing ? checked.standard : asked;

  // The unsaved text can already have what the saved one lacks.
  const open = new Set(
    missingSections(base.text, standard.sections, false).map((item) => item.name),
  );
  const unticked = base.fromDraft ? openBoxes(base.text) : 0;
  const stillMissing = (item: StandardMissing) =>
    !base.fromDraft ||
    item.kind === "field" ||
    (item.kind === "section" && open.has(item.name)) ||
    (item.kind === "done" &&
      (item.name === "checked"
        ? open.has(checked.heading)
        : item.name !== "boxes" || unticked > 0));
  const left = missing.filter(stillMissing);
  // How it was checked can be written here. For the rest there is only a reason.
  const gaps = left.flatMap((item): StandardMissing[] => {
    if (item.kind !== "done") return [item];
    const known = left.some((other) => other.kind === "section" && other.name === checked.heading);
    return item.name !== "checked" || known ? [] : [{ kind: "section", name: checked.heading }];
  });
  const isChecked = (item: StandardMissing) =>
    finishing && item.kind === "section" && item.name === checked.heading;
  const rest = left
    .filter((item) => item.kind === "done" && item.name !== "checked")
    .map((item) => (item.name === "boxes" && base.fromDraft ? { ...item, count: unticked } : item));
  // Both dates stand in one control, at the place of the first one that is missing.
  const shown = gaps.filter((item, index) => !isDate(item) || gaps.findIndex(isDate) === index);
  const isEmpty = (item: StandardMissing) =>
    item.kind === "section" ? !/[\p{L}\p{Nd}]/u.test(texts[item.name] ?? "") : !isFilled(item.name);

  const leavesOut = rest.length > 0 || gaps.some((item) => isChecked(item) && isEmpty(item));
  const why = reason.trim();

  const submit = async () => {
    setTried(true);
    if (pending || gaps.some((item) => !isChecked(item) && isEmpty(item))) return;
    if (leavesOut && !why) return;
    const text = gaps
      .filter((item) => item.kind === "section" && !isEmpty(item))
      .reduce(
        (now, item) => fillSection(now, standard, item.name, texts[item.name] ?? ""),
        base.text,
      );
    setPending(true);
    setError(null);
    try {
      await send(
        text !== base.text || base.fromDraft ? text : undefined,
        leavesOut ? why : undefined,
      );
      if (leavesOut) onReason(why);
      base.settle();
      setDraft(null);
      await onDone();
    } catch (failure) {
      if (isUnmet(failure)) {
        // What was filled in before goes along again.
        const isNew = (item: StandardMissing) =>
          !failure.missing.some((next) => next.kind === item.kind && next.name === item.name);
        const before = missing.filter((item) => item.kind !== "done" && isNew(item));
        setMissing([...before, ...failure.missing]);
        setTried(false);
      }
      if (isApiError(failure, "stale")) onStale();
      // The next question is no failure.
      if (isApiError(failure, "done_unmet") && !finishing) markErrorShown(failure);
      else setError(failure);
    } finally {
      setPending(false);
    }
  };

  return (
    <form
      ref={focusFirstField}
      className="contents"
      onSubmit={(event: FormEvent) => {
        event.preventDefault();
        event.stopPropagation();
        void submit();
      }}
    >
      <Head title={finishing && finishTitle ? finishTitle : title}>
        <p className="break-words text-foreground">{subject}</p>
        <p>{finishing ? t("standards.done.missing") : purpose}</p>
        {base.fromDraft && <p>{t("standards.complete.fromDraft")}</p>}
      </Head>
      <DialogBody>
        <DoneGaps gaps={rest} />
        {shown.map((item, index) => (
          <Gap
            key={isDate(item) ? "dates" : `${item.kind}:${item.name}`}
            name={isDate(item) ? t("issues.when.dates") : missingName(item, project?.fields)}
            hideName={isDate(item)}
            guidance={
              item.kind === "section"
                ? standard.sections.find(
                    (section) => sectionKey(section.heading) === sectionKey(item.name),
                  )?.guidance
                : undefined
            }
            problem={
              tried &&
              !isChecked(item) &&
              (isDate(item) ? gaps.filter(isDate).some(isEmpty) : isEmpty(item))
                ? t(
                    item.kind === "section"
                      ? "standards.complete.sectionEmpty"
                      : "standards.complete.fieldEmpty",
                  )
                : undefined
            }
          >
            {item.kind === "section" ? (
              <Editor
                compact
                autoFocus={index === 0}
                value={texts[item.name] ?? ""}
                onChange={(text) => {
                  const next = { ...texts, [item.name]: text };
                  setDraft(Object.values(next).some((part) => part.trim()) ? next : null);
                }}
                onSubmit={() => void submit()}
                onUpload={upload}
                workspaceId={workspace.id}
                placeholder={item.name}
              />
            ) : (
              renderField(item.name)
            )}
          </Gap>
        ))}
        {finishing && left.some((item) => item.kind === "done") && (
          <ReasonField
            autoFocus={shown.length === 0}
            value={reason}
            onChange={setReason}
            problem={
              tried && leavesOut && !why
                ? t(rest.length > 0 ? "standards.done.reasonEmpty" : "standards.done.eitherEmpty")
                : undefined
            }
          />
        )}
      </DialogBody>
      <FormError error={error} />
      <DialogFooter className="sm:items-center">
        {count > 1 && (
          <span className="mr-auto text-muted-foreground tabular-nums">
            {t("standards.complete.step", { step, count })}
          </span>
        )}
        <Button type="button" variant="outline" disabled={pending} onClick={onCancel}>
          {t(later ? "standards.complete.later" : "common.cancel")}
        </Button>
        {count > step && (
          <Button type="button" variant="outline" disabled={pending} onClick={onSkip}>
            {t("standards.complete.skip")}
          </Button>
        )}
        <Button type="submit" pending={pending}>
          {t(
            later
              ? "common.save"
              : finishing
                ? "standards.done.submit"
                : "standards.complete.submit",
          )}
        </Button>
      </DialogFooter>
    </form>
  );
}

const isDate = (item: StandardMissing) =>
  item.kind === "field" && (item.name === "start_date" || item.name === "due_date");

/** The dialog opens before its form is loaded. An editor that comes first takes the focus itself. */
function focusFirstField(form: HTMLFormElement | null) {
  form?.querySelector("fieldset")?.querySelector<HTMLElement>("button, input")?.focus();
}

/** One missing section or field, with its guidance. */
function Gap({
  name,
  hideName,
  guidance,
  problem,
  children,
}: {
  name: string;
  /** For controls that show names of their own. */
  hideName?: boolean;
  guidance: string | undefined;
  problem: string | undefined;
  children: ReactNode;
}) {
  const id = useId();
  return (
    <fieldset aria-labelledby={id} className="grid min-w-0 gap-1.5">
      <span id={id} className={hideName ? "sr-only" : "font-medium"}>
        {name}
      </span>
      {guidance && (
        <div className="text-muted-foreground">
          <Markdown value={guidance} />
        </div>
      )}
      {children}
      {problem && (
        <p role="alert" className="text-destructive text-xs">
          {problem}
        </p>
      )}
    </fieldset>
  );
}

function GapField({
  name,
  project,
  lookup,
  saved,
  values,
  onChange,
}: {
  name: string;
  project: ProjectDetail;
  lookup: Lookup;
  /** The dates without this dialog. */
  saved: When;
  values: IssueInput;
  onChange: (values: IssueInput) => void;
}) {
  const [estimate, setEstimate] = useState("");
  const label = missingName({ kind: "field", name }, project.fields);

  switch (name) {
    case "assignee_id":
      return (
        <UserPicker
          workspaceId={lookup.workspaceId}
          label={label}
          value={values.assignee_id ?? null}
          onChange={(id) => onChange({ assignee_id: id ?? undefined })}
          className="w-full border-input"
        />
      );
    case "priority": {
      const priority = values.priority ?? "none";
      return (
        <PriorityPicker
          value={priority}
          onChange={(next) => onChange({ priority: next })}
          trigger={
            <ChoiceButton label={label} text={t(`common.priority.${priority}`)}>
              <PriorityIcon priority={priority} decorative />
            </ChoiceButton>
          }
        />
      );
    }
    case "due_date":
    case "start_date": {
      return (
        <WhenField
          value={whenOf({
            start_date: values.start_date ?? saved.start,
            due_date: values.due_date ?? saved.due,
          })}
          onChange={(next) =>
            onChange({ start_date: undefined, due_date: undefined, ...whenChange(saved, next) })
          }
        />
      );
    }
    case "estimate":
      return (
        <Input
          inputMode="decimal"
          aria-label={label}
          value={estimate}
          onChange={(event) => {
            setEstimate(event.target.value);
            const points = readNumber(event.target.value);
            onChange({ estimate: points > 0 ? points : undefined });
          }}
        />
      );
    case "label_ids": {
      const labels = lookup.labels({ label_ids: values.label_ids ?? [] });
      return (
        <LabelPicker
          value={values.label_ids ?? []}
          onChange={(label_ids) => onChange({ label_ids })}
          trigger={
            <ChoiceButton
              label={label}
              text={labels.map((item) => item.name).join(", ") || undefined}
            />
          }
        />
      );
    }
    default: {
      const field = project.fields.find((item) => name === `field:${item.id}`);
      if (!field) return null;
      return (
        <BoxedContext value={true}>
          <FieldInput
            editable
            field={field}
            value={values.fields?.[field.id]}
            lookup={lookup}
            onChange={(value) => onChange({ fields: { ...values.fields, [field.id]: value } })}
          />
        </BoxedContext>
      );
    }
  }
}
