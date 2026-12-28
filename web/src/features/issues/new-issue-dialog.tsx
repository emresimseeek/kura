import { type FormEvent, type ReactNode, useId, useMemo, useRef, useState } from "react";
import { toast } from "sonner";
import { isApiError } from "@/api/client";
import { useDraftUpload } from "@/api/issue-extras";
import { useIssueTemplates } from "@/api/issue-templates";
import { useCreateIssue, useIssue } from "@/api/issues";
import { limits } from "@/api/limits";
import { useSprints } from "@/api/planning";
import { canWriteProject, useProjectDetail, useProjects } from "@/api/projects";
import { useProjectStandards } from "@/api/standards";
import type {
  FieldValue,
  Issue,
  IssueCreate,
  IssueTemplate,
  ProjectDetail,
  ProjectStandard,
  StandardField,
  StandardMissing,
} from "@/api/types";
import { Editor } from "@/components/editor";
import { EmptyState } from "@/components/empty-state";
import { ErrorState, FormError } from "@/components/error-state";
import { IssueTypeIcon, PriorityIcon, StatusIcon } from "@/components/issue-icons";
import { ProjectIcon } from "@/components/project-icon";
import { FormSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { UserPicker } from "@/components/user-picker";
import { useWorkspace } from "@/features/shell";
import {
  addSection,
  Checklist,
  jumpSoon,
  jumpTo,
  missingFields,
  missingSections,
  standardsForNew,
  useBeforeDone,
} from "@/features/standards";
import { useDraft } from "@/hooks/use-draft";
import { t } from "@/i18n";
import { persisted } from "@/lib/persisted";
import { cn } from "@/lib/utils";
import { ChoiceButton } from "./choice-button";
import { FieldInput } from "./detail/field-input";
import { BoxedContext, calmFieldClass, Property, readNumber } from "./detail/parts";
import { RepeatPicker, repeatText } from "./detail/repeat";
import { useLookup } from "./lookup";
import { lastProject, type NewIssueOptions } from "./new-issue";
import { AlsoCreates, leftOutText, TemplatePicker } from "./new-issue-template";
import { filledBy, firstTemplate, refill } from "./new-issue-values";
import { openIssue } from "./open-issue";
import { OptionPicker } from "./picker";
import {
  IssuePicker,
  LabelPicker,
  PriorityPicker,
  SprintPicker,
  StatusPicker,
  TypePicker,
} from "./property-pickers";
import { type CloseSimilar, SimilarIssues } from "./similar-issues";
import { TextOffer, useStartingText } from "./starting-text";
import { whenOf } from "./when";
import { WhenField } from "./when-field";

interface NewIssueDialogProps {
  options: NewIssueOptions;
  /** The issue that was created last, or null. */
  onDone: (created: Issue | null) => void;
}

/** Whether the form lists the fields that few issues need. */
const moreFields = persisted("new-issue-more-fields", false);

export default function NewIssueDialog({ options, onDone }: NewIssueDialogProps) {
  const workspace = useWorkspace();
  const projects = useProjects(workspace.id);
  const writable = (projects.data ?? []).filter(canWriteProject);
  const [chosen, setChosen] = useState(options.projectId ?? lastProject.get());
  const projectId = (writable.find((project) => project.id === chosen) ?? writable[0])?.id;
  const project = useProjectDetail(projectId);
  // While standards are on, the text starts with the one of the type, so the form waits for it.
  const standards = useProjectStandards(projectId);
  // One of them can be the start of every new issue. The form works without them as well.
  const templates = useIssueTemplates(projectId);
  // Choosing another project keeps the form and what is in it until that project is loaded.
  const [shown, setShown] = useState<{
    project: ProjectDetail;
    standards?: ProjectStandard[];
    templates?: IssueTemplate[];
  }>();
  if (
    project.data &&
    !standards.isPending &&
    !templates.isPending &&
    (shown?.project !== project.data ||
      shown.standards !== standards.data ||
      shown.templates !== templates.data)
  ) {
    setShown({ project: project.data, standards: standards.data, templates: templates.data });
  }
  const asked = useMemo(
    () => (shown ? standardsForNew(shown.project, shown.standards) : []),
    [shown],
  );
  // With "create more" the dialog answers when it is closed.
  const [created, setCreated] = useState<Issue | null>(null);
  const closeSimilar: CloseSimilar = useRef(null);
  const failed = projects.isError ? projects : project.isError ? project : null;
  const problem = failed && (
    <ErrorState error={failed.error} onRetry={() => void failed.refetch()} />
  );
  const noProject = projects.data !== undefined && writable.length === 0;

  return (
    <Dialog open onOpenChange={(open) => !open && onDone(created)}>
      <DialogContent
        instant
        className="sm:max-w-2xl"
        onEscapeKeyDown={(event) => closeSimilar.current?.() && event.preventDefault()}
      >
        <DialogHeader>
          <DialogTitle>{t("issues.create.title")}</DialogTitle>
          <DialogDescription className="sr-only">
            {t("issues.create.description")}
          </DialogDescription>
        </DialogHeader>
        {!shown && problem}
        {shown && (
          <NewIssueForm
            options={options}
            project={shown.project}
            standards={asked}
            templates={shown.templates ?? noTemplates}
            loading={shown.project.id !== projectId}
            problem={problem}
            closeSimilar={closeSimilar}
            onCreated={(issue, more) => {
              lastProject.set(issue.project_id);
              setCreated(issue);
              if (!more) onDone(issue);
            }}
            picker={
              <OptionPicker
                label={t("issues.field.project")}
                options={writable.map((item) => ({
                  value: item.id,
                  label: item.name,
                  icon: <ProjectIcon project={item} />,
                }))}
                value={[projectId ?? shown.project.id]}
                onChange={([next = ""]) => setChosen(next)}
                trigger={
                  <Button
                    type="button"
                    variant="outline"
                    className="min-w-0 border-input font-normal"
                    aria-label={`${t("issues.field.project")}: ${shown.project.name}`}
                  >
                    <ProjectIcon project={shown.project} />
                    <span className="truncate">{shown.project.name}</span>
                  </Button>
                }
              />
            }
          />
        )}
        {!failed && !shown && noProject && (
          <EmptyState
            title={t("issues.create.noProject")}
            description={t("issues.create.noProjectDescription")}
          />
        )}
        {!failed && !shown && !noProject && <FormSkeleton />}
      </DialogContent>
    </Dialog>
  );
}

const noTemplates: IssueTemplate[] = [];

type Values = Omit<IssueCreate, "title" | "description" | "page_id" | "fields" | "template">;

interface Text {
  title: string;
  /** Left out for as long as it is only what the standard of the type gives. */
  description?: string;
  type_id?: string;
  template_id?: string;
}

const emptyText: Text = { title: "" };

function startValues(options: NewIssueOptions, project: ProjectDetail): Values {
  // Everything but the days belongs to one project.
  const here = !options.projectId || options.projectId === project.id;
  return {
    // Left out for as long as nobody chose one. The server decides then.
    status_id: project.statuses.find((item) => here && item.id === options.statusId)?.id,
    parent_id: here ? options.parentId : undefined,
    sprint_id: here ? options.sprintId : undefined,
    start_date: options.startDate,
    due_date: options.dueDate,
  };
}

function NewIssueForm({
  options,
  project,
  standards,
  templates,
  loading,
  problem,
  picker,
  closeSimilar,
  onCreated,
}: {
  options: NewIssueOptions;
  project: ProjectDetail;
  standards: ProjectStandard[];
  templates: IssueTemplate[];
  /** Another project was chosen, which is not here yet. */
  loading: boolean;
  /** Why that project cannot be loaded. */
  problem: ReactNode;
  /** Chooses the project. */
  picker: ReactNode;
  closeSimilar: CloseSimilar;
  onCreated: (issue: Issue, more: boolean) => void;
}) {
  const workspace = useWorkspace();
  const create = useCreateIssue();
  const projects = useMemo(() => [project], [project]);
  const lookup = useLookup(workspace.id, projects);
  const moreId = useId();
  const form = useRef<HTMLFormElement>(null);
  const titleField = useRef<HTMLInputElement>(null);

  // What someone typed survives closing the dialog. Given text does so once it was edited, unless
  // another text waits already.
  const given =
    options.fromLink || options.title !== undefined || options.description !== undefined;
  const [typed, setTyped, typedSent] = useDraft<Text>("new-issue");
  const [free] = useState(typed === null);
  const [own, setOwn] = useState<Text>({
    title: options.title ?? "",
    description: options.description || undefined,
  });
  const text = given ? own : (typed ?? emptyText);

  /** The one that a form starts with that holds nothing of anybody yet. */
  const startWith = () =>
    text.title || text.description ? undefined : firstTemplate(options, project, templates);
  // It stays as it was when it was chosen, also when it is replaced or deleted meanwhile.
  const [template, setTemplate] = useState(() =>
    options.templateId
      ? firstTemplate(options, project, templates)
      : given || !typed
        ? startWith()
        : templates.find((item) => item.id === typed.template_id),
  );
  const current = templates.find((item) => item.id === template?.id);
  /** What the form was filled with. What differs from it was changed by hand. */
  const [filled, setFilled] = useState(() => filledBy(options, project, template));
  const [chosen, setValues] = useState<Values>(() => {
    const before = given ? undefined : typed?.type_id;
    const kept = !options.typeId && project.types.find((type) => type.id === before)?.id;
    const { estimate: _, fields: __, ...values } = filled;
    return { ...startValues(options, project), ...values, type_id: kept || filled.type_id };
  });
  const [fields, setFields] = useState(filled.fields);
  const [estimate, setEstimate] = useState(filled.estimate);
  /** Someone removed the title that the template gave. */
  const [titleCleared, setTitleCleared] = useState(false);
  const [valuesOf, setValuesOf] = useState(project.id);
  const [more, setMore] = useState(false);
  const [round, setRound] = useState(0);
  const [tried, setTried] = useState(false);
  /** Someone wanted to create it while the standard still missed something. */
  const [asked, setAsked] = useState(false);
  const [backlogAction, setBacklogAction] = useState<{ id: string; name: string } | null>(null);
  const beforeDone = useBeforeDone();
  // What had a value when the other fields were folded stays, also while it is emptied to be written anew.
  const [kept, setKept] = useState<ReadonlySet<StandardField>>(new Set());
  /** Fills the form anew and returns its values. What was changed by hand stays. */
  const fill = (next: IssueTemplate | undefined, base: Values, from: NewIssueOptions): Values => {
    const start = filledBy(from, project, next);
    const { priority = "none", assignee_id, label_ids = [] } = base;
    const now = { priority, assignee_id, label_ids, estimate, fields };
    const { estimate: points, fields: own, ...values } = refill(now, filled, start);
    setTemplate(next);
    setFilled(start);
    setEstimate(points);
    setFields(own);
    setTitleCleared(false);
    setAsked(false);
    beforeDone.clear();
    return { ...base, ...values };
  };
  let values = chosen;
  if (valuesOf !== project.id) {
    // Another project has other statuses, types, fields and templates.
    const { start_date, due_date } = chosen;
    const base = { ...chosen, ...startValues(options, project), start_date, due_date };
    values = fill(startWith(), base, { ...options, typeId: undefined });
    setFields((now) =>
      Object.fromEntries(
        Object.entries(now).filter(([id]) => project.fields.some((field) => field.id === id)),
      ),
    );
    setValuesOf(project.id);
    setValues(values);
  }
  // A refusal is about what was sent.
  const settle = () => {
    if (create.isError) create.reset();
  };
  const change = (next: Partial<Values>) => {
    settle();
    setValues((current) => ({ ...current, ...next }));
  };
  const setText = (change: Partial<Text>) => {
    settle();
    const next = { ...text, type_id: values.type_id, template_id: template?.id, ...change };
    if (given) setOwn(next);
    if (!given || free) setTyped(next.title || next.description ? next : null);
  };
  const body = useStartingText({
    standards,
    typeId: values.type_id,
    template: template?.description,
    startedFor: given ? undefined : typed?.type_id,
    own: text.description || undefined,
    setOwn: (description, type_id) => setText({ description, type_id }),
  });
  const title = text.title || (titleCleared ? "" : (template?.title ?? ""));
  const chooseTemplate = (id: string) => {
    if (id === (template?.id ?? "")) return;
    const next = templates.find((item) => item.id === id);
    // Without a template a type that was chosen by hand stays as well.
    const byHand = !next && chosen.type_id !== filled.type_id;
    const values = fill(next, chosen, byHand ? { ...options, typeId: chosen.type_id } : options);
    setValues(values);
    const { type_id } = values;
    const description = body.changeTemplate(next?.description, type_id);
    setText({ description, type_id, template_id: next?.id });
  };

  const type = project.types.find((item) => item.id === values.type_id);
  const parent = useIssue(workspace.id, values.parent_id).data;
  const labels = lookup.labels({ label_ids: values.label_ids ?? [] });
  const required = project.fields.filter((field) => field.required);
  const { standard } = body;
  const shownFields = project.fields.filter(
    (field) =>
      field.required ||
      fields[field.id] !== undefined ||
      standard.fields.includes(`field:${field.id}`),
  );
  const fieldValue = (id: string, fallback: FieldValue) => fields[id] ?? fallback;
  const missing = required.filter((field) => isEmpty(fieldValue(field.id, field.default_value)));
  const points = readNumber(estimate);
  const estimateInvalid = estimate.trim() !== "" && !(points >= 0);
  const needsParent = type?.level === "subtask" && !values.parent_id;
  const ready = title.trim() !== "" && missing.length === 0 && !needsParent && !estimateInvalid;

  const gaps = [
    ...missingSections(body.text, standard.sections),
    ...missingFields(standard, {
      ...values,
      estimate: points,
      fields: Object.fromEntries(
        shownFields.map((field) => [field.id, fieldValue(field.id, field.default_value)]),
      ),
    }),
  ];
  const refused = isApiError(create.error, "standard_unmet");
  const forAgent = lookup.user(values.assignee_id ?? null)?.kind === "agent";
  /** The other way out, once it was refused or asked for more. */
  const toBacklog =
    (refused || asked) && gaps.length > 0 && !forAgent
      ? project.statuses.find((item) => item.category === "backlog")
      : undefined;
  const sendingBacklog =
    create.isPending && backlogAction !== null && create.variables.status_id === backlogAction.id;
  const shownBacklog = toBacklog ?? (sendingBacklog ? backlogAction : undefined);
  // Without a choice the server takes the first one to do.
  const status =
    project.statuses.find((item) => item.id === values.status_id) ??
    project.statuses.find((item) => item.category === "todo") ??
    project.statuses.find((item) => item.category !== "done");

  const jump = (item: StandardMissing) => {
    if (jumpTo(form.current, item) || item.kind === "field") return;
    body.setText(addSection(body.text, standard, item.name));
    jumpSoon(() => form.current, item);
  };

  const submit = (backlog?: { id: string; name: string }) => {
    const statusId = backlog?.id ?? values.status_id;
    setTried(true);
    if (!title.trim()) titleField.current?.focus();
    if (!ready || loading || create.isPending) return;
    // Only the backlog takes it as it is, and nothing incomplete goes to an agent.
    const waits = project.statuses.some(
      (item) => item.id === statusId && item.category === "backlog",
    );
    if (gaps[0] && (forAgent || !waits)) {
      setAsked(true);
      jumpTo(form.current, gaps[0]);
      return;
    }
    setBacklogAction(backlog ?? null);
    create.mutate(
      {
        ...values,
        status_id: statusId,
        parent_id: type?.level === "epic" ? undefined : values.parent_id,
        projectId: project.id,
        title: title.trim(),
        description: body.written,
        // What was emptied here must not come back from the template.
        assignee_id: values.assignee_id ?? (current ? "" : undefined),
        estimate: estimate.trim() ? points : current ? 0 : undefined,
        fields,
        template: current?.id,
        page_id: options.pageId,
        done_reason: beforeDone.reason,
      },
      {
        onError: beforeDone.onError,
        onSettled: () => setBacklogAction(null),
        onSuccess: (issue) => {
          const count = issue.sub_issues.length;
          const done = count
            ? t("issues.create.doneWith", { key: issue.key, count })
            : t("issues.create.done", { key: issue.key });
          // Said above already, unless it changed since.
          const news = issue.left_out.filter(
            (item) => !current?.left_out.some((known) => known.name === item.name),
          );
          toast.success(done, {
            description: leftOutText(news),
            action: { label: t("issues.create.open"), onClick: () => openIssue(issue.key) },
          });
          // Text that was typed in the meantime is for the next one.
          if (given) setOwn((now) => (now === text ? emptyText : now));
          if (typed) typedSent(typed);
          body.startAgain();
          setTitleCleared(false);
          setTried(false);
          setAsked(false);
          beforeDone.clear();
          setRound((count) => count + 1);
          onCreated(issue, more);
        },
      },
    );
  };

  const all = moreFields.use();
  /** Fields that few issues need appear when they are asked for or have a value. */
  const shows = (name: StandardField, value: string | undefined) =>
    all || standard.fields.includes(name) || kept.has(name) || Boolean(value);

  /** Files wait in the workspace until the issue that shows them is saved. */
  const { upload } = useDraftUpload(workspace.id);

  return (
    <form
      ref={form}
      onSubmit={(event: FormEvent) => {
        event.preventDefault();
        submit();
      }}
      onKeyDown={(event) => {
        if (event.key !== "Enter" || !(event.metaKey || event.ctrlKey)) return;
        // The checkbox refuses Enter by itself and has no other use for it.
        const refused = event.target instanceof Element && event.target.role === "checkbox";
        if (event.defaultPrevented && !refused) return;
        event.preventDefault();
        submit();
      }}
      className="contents"
    >
      <DialogBody className="gap-3">
        {/* A long name gets a line of its own on a phone, and is cut only there. */}
        <div className="flex min-w-0 flex-wrap gap-2 *:max-w-full">
          {picker}
          <TypePicker
            project={project}
            value={values.type_id ?? ""}
            onChange={(type_id) => {
              body.changeType(type_id);
              setAsked(false);
              beforeDone.clear();
              change({ type_id });
            }}
            trigger={
              <Button
                type="button"
                variant="outline"
                className="min-w-0 border-input font-normal"
                aria-label={`${t("issues.field.type")}: ${type?.name ?? t("common.none")}`}
              >
                {type && <IssueTypeIcon type={type} decorative />}
                <span className="truncate">{type?.name}</span>
              </Button>
            }
          />
          {(templates.length > 0 || template) && (
            <TemplatePicker templates={templates} value={template} onChange={chooseTemplate} />
          )}
        </div>
        {problem}
        <Notes
          lines={[
            ...(options.notes ?? []),
            leftOutText(template?.left_out ?? []),
            template && !current && !loading ? t("issues.template.gone") : null,
          ]}
        />
        <div className="grid gap-1">
          <SimilarIssues
            key={round}
            project={project}
            title={text.title}
            except={values.parent_id}
            closer={closeSimilar}
          >
            {(room) => (
              <Input
                ref={titleField}
                data-title
                autoFocus
                maxLength={limits.title}
                aria-label={t("issues.field.title")}
                placeholder={t("issues.field.title")}
                aria-invalid={tried && !title.trim()}
                value={title}
                className={cn("font-medium", room)}
                onChange={(event) => {
                  setTitleCleared(!event.target.value);
                  setText({ title: event.target.value });
                }}
              />
            )}
          </SimilarIssues>
          {tried && !title.trim() && (
            <p role="alert" className="text-destructive text-xs">
              {t("issues.draft.titleRequired")}
            </p>
          )}
        </div>
        <Editor
          key={`description-${round}`}
          compact
          value={body.text}
          onChange={body.setText}
          onUpload={upload}
          workspaceId={workspace.id}
          placeholder={t("issues.description.placeholder")}
        />
        <TextOffer body={body} typeName={type?.name ?? ""} />
        {(standard.fields.length > 0 || standard.sections.some((section) => section.required)) && (
          <Checklist
            showComplete
            missing={gaps}
            fields={project.fields}
            urgent={refused || asked}
            onJump={jump}
          />
        )}
        <div className="grid grid-cols-1 gap-x-6 gap-y-1 sm:grid-cols-2">
          <Property label={t("issues.field.status")}>
            <StatusPicker
              free
              project={project}
              value={status?.id ?? ""}
              onChange={(status_id) => {
                beforeDone.clear();
                change({ status_id });
              }}
              trigger={
                <ChoiceButton label={t("issues.field.status")} text={status?.name}>
                  {status && <StatusIcon status={status} decorative />}
                </ChoiceButton>
              }
            />
          </Property>
          <Property label={t("issues.field.assignee")} field="assignee_id">
            <UserPicker
              workspaceId={workspace.id}
              label={t("issues.field.assignee")}
              value={values.assignee_id ?? null}
              onChange={(id) => change({ assignee_id: id ?? undefined })}
              className="w-full border-input"
            />
          </Property>
          <Property label={t("issues.field.priority")} field="priority">
            <PriorityPicker
              value={values.priority ?? "none"}
              onChange={(priority) => change({ priority })}
              trigger={
                <ChoiceButton
                  label={t("issues.field.priority")}
                  text={t(`common.priority.${values.priority ?? "none"}`)}
                >
                  <PriorityIcon priority={values.priority ?? "none"} decorative />
                </ChoiceButton>
              }
            />
          </Property>
          <Property label={t("issues.field.labels")} field="label_ids">
            <LabelPicker
              value={values.label_ids ?? []}
              onChange={(label_ids) => change({ label_ids })}
              trigger={
                <ChoiceButton
                  label={t("issues.field.labels")}
                  text={labels.map((label) => label.name).join(", ") || undefined}
                />
              }
            />
          </Property>
          <WhenField
            names="beside"
            value={whenOf(values)}
            onChange={({ start, due }) =>
              change({ start_date: start ?? undefined, due_date: due ?? undefined })
            }
            offer={
              parent && {
                label: t("planning.dates.title", { key: parent.key }),
                value: whenOf(parent),
              }
            }
          />
          {project.sprints_enabled && (
            <Property label={t("issues.field.sprint")}>
              <SprintChoice
                projectId={project.id}
                value={values.sprint_id}
                onChange={(sprint_id) => change({ sprint_id })}
              />
            </Property>
          )}
          {type?.level !== "epic" && (all || type?.level === "subtask" || values.parent_id) && (
            <Property label={t("issues.field.parent")}>
              <ParentChoice
                project={project}
                value={values.parent_id}
                onChange={(parent_id) => change({ parent_id })}
              />
            </Property>
          )}
          {(shows("estimate", estimate) || filled.estimate) && (
            <Property label={t("issues.field.estimate")} field="estimate">
              <Input
                inputMode="decimal"
                aria-label={t("issues.field.estimate")}
                className={calmFieldClass}
                aria-invalid={estimateInvalid}
                placeholder={t("common.none")}
                value={estimate}
                onChange={(event) => setEstimate(event.target.value)}
              />
            </Property>
          )}
          {(all || values.recurrence) && (
            <Property label={t("issues.field.repeat")}>
              <RepeatPicker
                value={values.recurrence ?? null}
                onChange={(rule) => change({ recurrence: rule || undefined })}
                trigger={
                  <ChoiceButton
                    label={t("issues.field.repeat")}
                    text={repeatText(values.recurrence ?? null) ?? undefined}
                  />
                }
              />
            </Property>
          )}
          <BoxedContext value={true}>
            {shownFields.map((field) => (
              <Property key={field.id} label={field.name} field={`field:${field.id}`}>
                <FieldInput
                  editable
                  field={field}
                  value={fieldValue(field.id, field.default_value)}
                  lookup={lookup}
                  onChange={(value) => setFields((current) => ({ ...current, [field.id]: value }))}
                />
              </Property>
            ))}
          </BoxedContext>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            edge="start"
            aria-expanded={all}
            className="self-center justify-self-start text-muted-foreground"
            onClick={() => {
              const filled = new Set<StandardField>();
              if (estimate) filled.add("estimate");
              setKept(filled);
              moreFields.set(!all);
            }}
          >
            {t(all ? "issues.create.fewerFields" : "issues.create.moreFields")}
          </Button>
        </div>
        {tried && (missing.length > 0 || needsParent) && (
          <p role="alert" className="text-destructive">
            {t("issues.create.missing", {
              names: [
                ...(needsParent ? [t("issues.field.parent")] : []),
                ...missing.map((field) => field.name),
              ].join(", "),
            })}
          </p>
        )}
        {estimateInvalid && (
          <p role="alert" className="text-destructive">
            {`${t("issues.field.estimate")}: ${t("issues.fields.invalid.number")}`}
          </p>
        )}
        {beforeDone.field}
        {/* The checklist and the lines above say what a standard misses. */}
        {!(refused && gaps.length > 0) && !isApiError(create.error, "done_unmet") && (
          <FormError error={create.error} />
        )}
      </DialogBody>
      <AlsoCreates key={current?.id} titles={current?.sub_issues ?? []} />
      <div className="flex shrink-0 flex-wrap items-center gap-3">
        <div className="mr-auto flex items-center gap-2">
          <Checkbox
            id={moreId}
            checked={more}
            onCheckedChange={(checked) => setMore(checked === true)}
          />
          <Label htmlFor={moreId}>{t("issues.create.more")}</Label>
        </div>
        {/* Two buttons fill a line of their own on a phone. */}
        <div className={cn("flex flex-wrap gap-3", shownBacklog && "max-sm:w-full max-sm:*:grow")}>
          {shownBacklog && (
            <Button
              type="button"
              variant="outline"
              pending={sendingBacklog}
              disabled={create.isPending || loading}
              onClick={() => submit(shownBacklog)}
            >
              {t("standards.new.createInBacklog", { status: shownBacklog.name })}
            </Button>
          )}
          <Button
            type="submit"
            pending={(create.isPending && !sendingBacklog) || loading}
            disabled={sendingBacklog}
            aria-keyshortcuts="Meta+Enter Control+Enter"
          >
            {t("issues.create.submit")}
          </Button>
        </div>
      </div>
    </form>
  );
}

/** What the form does not show, one quiet line for each. */
function Notes({ lines }: { lines: (string | null)[] }) {
  const shown = lines.filter(Boolean);
  if (shown.length === 0) return null;
  return (
    <div role="status" className="text-muted-foreground">
      {shown.map((line) => (
        <p key={line} className="break-words">
          {line}
        </p>
      ))}
    </div>
  );
}

function isEmpty(value: FieldValue): boolean {
  return value === null || value === "" || (Array.isArray(value) && value.length === 0);
}

function SprintChoice({
  projectId,
  value,
  onChange,
}: {
  projectId: string;
  value: string | undefined;
  onChange: (sprintId: string | undefined) => void;
}) {
  const sprint = useSprints(projectId).data?.find((item) => item.id === value);
  return (
    <SprintPicker
      projectId={projectId}
      value={value ?? null}
      onChange={(next) => onChange(next || undefined)}
      trigger={<ChoiceButton label={t("issues.field.sprint")} text={sprint?.name} />}
    />
  );
}

function ParentChoice({
  project,
  value,
  onChange,
}: {
  project: ProjectDetail;
  value: string | undefined;
  onChange: (parentId: string | undefined) => void;
}) {
  const workspace = useWorkspace();
  const parent = useIssue(workspace.id, value).data;
  const types = project.types.filter((type) => type.level !== "subtask");
  const label = t("issues.field.parent");
  return (
    <IssuePicker
      label={label}
      query={{ project_id: project.id, type_id: types.map((type) => type.id) }}
      noneLabel={t("issues.none.parent")}
      onSelect={(issue) => onChange(issue?.id)}
      trigger={
        <ChoiceButton
          label={label}
          text={value && parent ? `${parent.key} ${parent.title}` : undefined}
        />
      }
    />
  );
}
