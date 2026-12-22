import { type FormEvent, type ReactNode, useId, useMemo, useRef, useState } from "react";
import { toast } from "sonner";
import { isApiError } from "@/api/client";
import { useDraftUpload } from "@/api/issue-extras";
import { useCreateIssue, useIssue } from "@/api/issues";
import { limits } from "@/api/limits";
import { useSprints } from "@/api/planning";
import { canWriteProject, useProjectDetail, useProjects } from "@/api/projects";
import { useProjectStandards } from "@/api/standards";
import type {
  FieldValue,
  Issue,
  IssueCreate,
  ProjectDetail,
  ProjectStandard,
  StandardField,
  StandardMissing,
} from "@/api/types";
import { DatePicker } from "@/components/date-picker";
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
} from "@/features/standards";
import { useDraft } from "@/hooks/use-draft";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { persisted } from "@/lib/persisted";
import { ChoiceButton } from "./choice-button";
import { FieldInput } from "./detail/field-input";
import { BoxedContext, calmFieldClass, Property, readNumber } from "./detail/parts";
import { RepeatPicker, repeatText } from "./detail/repeat";
import { useLookup } from "./lookup";
import type { NewIssueOptions } from "./new-issue";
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
import { StandardOffer, useStartingText } from "./starting-text";

interface NewIssueDialogProps {
  options: NewIssueOptions;
  /** The issue that was created last, or null. */
  onDone: (created: Issue | null) => void;
}

const noStandards: ProjectStandard[] = [];

/** The project of the issue that was created last. */
const lastProject = persisted("new-issue-project", "");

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
  // Choosing another project keeps the form and what is in it until that project is loaded.
  const [shown, setShown] = useState<{ project: ProjectDetail; standards?: ProjectStandard[] }>();
  if (
    project.data &&
    !standards.isPending &&
    (shown?.project !== project.data || shown.standards !== standards.data)
  ) {
    setShown({ project: project.data, standards: standards.data });
  }
  // With "create more" the dialog answers when it is closed.
  const [created, setCreated] = useState<Issue | null>(null);
  const failed = projects.isError ? projects : project.isError ? project : null;
  const problem = failed && (
    <ErrorState error={failed.error} onRetry={() => void failed.refetch()} />
  );
  const noProject = projects.data !== undefined && writable.length === 0;

  return (
    <Dialog open onOpenChange={(open) => !open && onDone(created)}>
      <DialogContent instant className="grid-rows-[auto_minmax(0,1fr)] sm:max-w-2xl">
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
            standards={(shown.project.standards_enabled && shown.standards) || noStandards}
            loading={shown.project.id !== projectId}
            problem={problem}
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

type Values = Omit<IssueCreate, "title" | "description" | "page_id" | "fields">;

interface Text {
  title: string;
  /** Left out for as long as it is only what the standard of the type gives. */
  description?: string;
  type_id?: string;
}

const emptyText: Text = { title: "" };

function startValues(options: NewIssueOptions, project: ProjectDetail, typeId?: string): Values {
  // Everything but the assignee belongs to one project.
  const here = !options.projectId || options.projectId === project.id;
  const type =
    project.types.find((item) => item.id === typeId) ??
    project.types.find((item) => item.level === "standard");
  return {
    type_id: type?.id,
    // Left out for as long as nobody chose one. The server decides then.
    status_id: project.statuses.find((item) => here && item.id === options.statusId)?.id,
    priority: "none",
    assignee_id: options.assigneeId,
    parent_id: here ? options.parentId : undefined,
    sprint_id: here ? options.sprintId : undefined,
    label_ids: [],
  };
}

function NewIssueForm({
  options,
  project,
  standards,
  loading,
  problem,
  picker,
  onCreated,
}: {
  options: NewIssueOptions;
  project: ProjectDetail;
  standards: ProjectStandard[];
  /** Another project was chosen, which is not here yet. */
  loading: boolean;
  /** Why that project cannot be loaded. */
  problem: ReactNode;
  /** Chooses the project. */
  picker: ReactNode;
  onCreated: (issue: Issue, more: boolean) => void;
}) {
  const workspace = useWorkspace();
  const create = useCreateIssue();
  const projects = useMemo(() => [project], [project]);
  const lookup = useLookup(workspace.id, projects);
  const moreId = useId();
  const form = useRef<HTMLFormElement>(null);
  const title = useRef<HTMLInputElement>(null);

  // What someone typed survives closing the dialog. Given text does so once it was edited, unless
  // another text waits already.
  const given = options.title !== undefined || options.description !== undefined;
  const [typed, setTyped, typedSent] = useDraft<Text>("new-issue");
  const [free] = useState(typed === null);
  const [own, setOwn] = useState<Text>({
    title: options.title ?? "",
    description: options.description || undefined,
  });
  const text = given ? own : (typed ?? emptyText);

  const [chosen, setValues] = useState(() =>
    startValues(options, project, given ? undefined : typed?.type_id),
  );
  const [fields, setFields] = useState<Record<string, FieldValue>>({});
  const [estimate, setEstimate] = useState("");
  const [valuesOf, setValuesOf] = useState(project.id);
  const [more, setMore] = useState(false);
  const [round, setRound] = useState(0);
  const [tried, setTried] = useState(false);
  // What had a value when the other fields were folded stays, also while it is emptied to be written anew.
  const [kept, setKept] = useState<ReadonlySet<StandardField>>(new Set());
  let values = chosen;
  if (valuesOf !== project.id) {
    // Another project has other statuses, types and fields.
    values = {
      ...chosen,
      ...startValues(options, project),
      priority: chosen.priority,
      assignee_id: chosen.assignee_id,
      label_ids: chosen.label_ids,
    };
    setValuesOf(project.id);
    setValues(values);
    setFields({});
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
    const next = { ...text, type_id: values.type_id, ...change };
    if (given) setOwn(next);
    if (!given || free) setTyped(next.title || next.description ? next : null);
  };
  const body = useStartingText({
    standards,
    typeId: values.type_id,
    startedFor: given ? undefined : typed?.type_id,
    own: text.description || undefined,
    setOwn: (description, type_id) => setText({ description, type_id }),
  });

  const type = project.types.find((item) => item.id === values.type_id);
  const labels = lookup.labels({ label_ids: values.label_ids ?? [] });
  const required = project.fields.filter((field) => field.required);
  const asked = body.standard;
  const shownFields = project.fields.filter(
    (field) => field.required || asked.fields.includes(`field:${field.id}`),
  );
  const fieldValue = (id: string, fallback: FieldValue) => fields[id] ?? fallback;
  const missing = required.filter((field) => isEmpty(fieldValue(field.id, field.default_value)));
  const points = readNumber(estimate);
  const estimateInvalid = estimate.trim() !== "" && !(points >= 0);
  const needsParent = type?.level === "subtask" && !values.parent_id;
  const datesInvalid = Boolean(
    values.start_date && values.due_date && values.start_date > values.due_date,
  );
  const ready =
    text.title.trim() !== "" &&
    missing.length === 0 &&
    !needsParent &&
    !estimateInvalid &&
    !datesInvalid;

  const gaps = [
    ...missingSections(body.text, asked.sections),
    ...missingFields(asked, {
      ...values,
      estimate: points,
      fields: Object.fromEntries(
        shownFields.map((field) => [field.id, fieldValue(field.id, field.default_value)]),
      ),
    }),
  ];
  const refused = isApiError(create.error, "standard_unmet");
  const backlog = project.statuses.find((item) => item.category === "backlog");
  const forAgent = lookup.user(values.assignee_id ?? null)?.kind === "agent";
  // Without a choice the server takes the first one to do, and the backlog when something misses.
  const waits = !values.status_id && gaps.length > 0 && !forAgent ? backlog : undefined;
  const status =
    project.statuses.find((item) => item.id === values.status_id) ??
    waits ??
    project.statuses.find((item) => item.category === "todo") ??
    project.statuses.find((item) => item.category !== "done");

  const jump = (item: StandardMissing) => {
    if (jumpTo(form.current, item) || item.kind === "field") return;
    body.setText(addSection(body.text, asked, item.name));
    jumpSoon(() => form.current, item);
  };

  const submit = (statusId = values.status_id) => {
    setTried(true);
    if (!text.title.trim()) title.current?.focus();
    if (!ready || loading || create.isPending) return;
    create.mutate(
      {
        ...values,
        status_id: statusId,
        parent_id: type?.level === "epic" ? undefined : values.parent_id,
        projectId: project.id,
        title: text.title.trim(),
        description: body.written,
        estimate: estimate.trim() ? points : undefined,
        fields,
        page_id: options.pageId,
      },
      {
        onSuccess: (issue) => {
          toast.success(t("issues.create.done", { key: issue.key }), {
            action: { label: t("issues.create.open"), onClick: () => openIssue(issue.key) },
          });
          // Text that was typed in the meantime is for the next one.
          if (given) setOwn((now) => (now === text ? emptyText : now));
          if (typed) typedSent(typed);
          body.startAgain();
          setTried(false);
          setRound((count) => count + 1);
          onCreated(issue, more);
        },
      },
    );
  };

  const all = moreFields.use();
  /** Fields that few issues need appear when they are asked for or have a value. */
  const shows = (name: StandardField, value: string | undefined) =>
    all || asked.fields.includes(name) || kept.has(name) || Boolean(value);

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
      className="grid min-h-0 grid-rows-[minmax(0,1fr)_auto] gap-4"
    >
      <div className="-mx-(--gutter) grid content-start gap-3 overflow-y-auto px-(--gutter)">
        <div className="flex min-w-0 gap-2">
          {picker}
          <TypePicker
            project={project}
            value={values.type_id ?? ""}
            onChange={(type_id) => {
              body.changeType(type_id);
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
        </div>
        {problem}
        <div className="grid gap-1">
          <Input
            key={round}
            ref={title}
            autoFocus
            maxLength={limits.title}
            aria-label={t("issues.field.title")}
            placeholder={t("issues.field.title")}
            aria-invalid={tried && !text.title.trim()}
            value={text.title}
            className="font-medium"
            onChange={(event) => setText({ title: event.target.value })}
          />
          {tried && !text.title.trim() && (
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
        <StandardOffer body={body} typeName={type?.name ?? ""} />
        {(asked.fields.length > 0 || asked.sections.some((section) => section.required)) && (
          <div className="grid gap-1 text-muted-foreground text-xs">
            <Checklist
              showComplete
              missing={gaps}
              fields={project.fields}
              urgent={refused}
              onJump={jump}
            />
            {waits && <p>{t("standards.new.toBacklog", { status: waits.name })}</p>}
          </div>
        )}
        <div className="grid gap-x-6 gap-y-1 sm:grid-cols-2">
          <Property label={t("issues.field.status")}>
            <StatusPicker
              free
              project={project}
              value={status?.id ?? ""}
              onChange={(status_id) => change({ status_id })}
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
          {shows("start_date", values.start_date) && (
            <Property label={t("issues.field.start")} field="start_date">
              <DatePicker
                label={t("issues.field.start")}
                value={values.start_date ?? null}
                onChange={(day) => change({ start_date: day ?? undefined })}
                trigger={
                  <ChoiceButton
                    label={t("issues.field.start")}
                    text={values.start_date && formatDay(values.start_date)}
                  />
                }
              />
            </Property>
          )}
          {shows("due_date", values.due_date) && (
            <Property label={t("issues.field.due")} field="due_date">
              <DatePicker
                label={t("issues.field.due")}
                placeholder={t("common.none")}
                value={values.due_date ?? null}
                onChange={(day) => change({ due_date: day ?? undefined })}
                trigger={
                  <ChoiceButton
                    label={t("issues.field.due")}
                    text={values.due_date && formatDay(values.due_date)}
                  />
                }
              />
            </Property>
          )}
          {shows("estimate", estimate) && (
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
              if (values.start_date) filled.add("start_date");
              if (values.due_date) filled.add("due_date");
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
        {datesInvalid && (
          <p role="alert" className="text-destructive">
            {t("planning.dates.order")}
          </p>
        )}
        {/* The checklist says what a standard misses. */}
        {!(refused && gaps.length > 0) && <FormError error={create.error} />}
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <div className="mr-auto flex items-center gap-2">
          <Checkbox
            id={moreId}
            checked={more}
            onCheckedChange={(checked) => setMore(checked === true)}
          />
          <Label htmlFor={moreId}>{t("issues.create.more")}</Label>
        </div>
        {refused && backlog && !forAgent && (
          <Button type="button" variant="outline" onClick={() => submit(backlog.id)}>
            {t("standards.new.createInBacklog", { status: backlog.name })}
          </Button>
        )}
        <Button
          type="submit"
          pending={create.isPending || loading}
          aria-keyshortcuts="Meta+Enter Control+Enter"
        >
          {t("issues.create.submit")}
        </Button>
      </div>
    </form>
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
