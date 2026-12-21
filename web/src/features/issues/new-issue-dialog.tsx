import {
  type ComponentProps,
  type FormEvent,
  type ReactNode,
  useId,
  useMemo,
  useState,
} from "react";
import { toast } from "sonner";
import { useDraftUpload } from "@/api/issue-extras";
import { useCreateIssue, useIssue } from "@/api/issues";
import { limits } from "@/api/limits";
import { useSprints } from "@/api/planning";
import { canWriteProject, useProjectDetail, useProjects } from "@/api/projects";
import type { FieldValue, Issue, IssueCreate, ProjectDetail } from "@/api/types";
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
import { useDraft } from "@/hooks/use-draft";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { persisted } from "@/lib/persisted";
import { FieldInput } from "./detail/field-input";
import { Property, readNumber } from "./detail/parts";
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

interface NewIssueDialogProps {
  options: NewIssueOptions;
  /** The issue that was created last, or null. */
  onDone: (created: Issue | null) => void;
}

/** The project of the issue that was created last. */
const lastProject = persisted("new-issue-project", "");

export default function NewIssueDialog({ options, onDone }: NewIssueDialogProps) {
  const workspace = useWorkspace();
  const projects = useProjects(workspace.id);
  const writable = (projects.data ?? []).filter(canWriteProject);
  const [chosen, setChosen] = useState(options.projectId ?? lastProject.get());
  const projectId = (writable.find((project) => project.id === chosen) ?? writable[0])?.id;
  const project = useProjectDetail(projectId);
  // With "create more" the dialog answers when it is closed.
  const [created, setCreated] = useState<Issue | null>(null);
  const failed = projects.isError ? projects : project.isError ? project : null;

  return (
    <Dialog open onOpenChange={(open) => !open && onDone(created)}>
      <DialogContent instant className="grid-rows-[auto_minmax(0,1fr)] sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{t("issues.create.title")}</DialogTitle>
          <DialogDescription className="sr-only">
            {t("issues.create.description")}
          </DialogDescription>
        </DialogHeader>
        {failed && <ErrorState error={failed.error} onRetry={() => void failed.refetch()} />}
        {!failed && project.data && (
          <NewIssueForm
            options={options}
            project={project.data}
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
                value={[project.data.id]}
                onChange={([next = ""]) => setChosen(next)}
                trigger={
                  <Button
                    type="button"
                    variant="outline"
                    className="min-w-0 font-normal"
                    aria-label={`${t("issues.field.project")}: ${project.data.name}`}
                  >
                    <ProjectIcon project={project.data} />
                    <span className="truncate">{project.data.name}</span>
                  </Button>
                }
              />
            }
          />
        )}
        {!failed && !project.data && projects.data && writable.length === 0 && (
          <EmptyState
            title={t("issues.create.noProject")}
            description={t("issues.create.noProjectDescription")}
          />
        )}
        {!failed && !project.data && !(projects.data && writable.length === 0) && <FormSkeleton />}
      </DialogContent>
    </Dialog>
  );
}

type Values = Omit<IssueCreate, "title" | "description" | "page_id" | "fields">;

interface Text {
  title: string;
  description: string;
}

function startValues(options: NewIssueOptions, project: ProjectDetail): Values {
  // Everything but the assignee belongs to one project.
  const here = !options.projectId || options.projectId === project.id;
  const status =
    project.statuses.find((item) => here && item.id === options.statusId) ??
    project.statuses.find((item) => item.category === "todo") ??
    project.statuses.find((item) => item.category !== "done");
  const type = project.types.find((item) => item.level === "standard");
  return {
    type_id: type?.id,
    status_id: status?.id,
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
  picker,
  onCreated,
}: {
  options: NewIssueOptions;
  project: ProjectDetail;
  /** Chooses the project. */
  picker: ReactNode;
  onCreated: (issue: Issue, more: boolean) => void;
}) {
  const workspace = useWorkspace();
  const create = useCreateIssue();
  const projects = useMemo(() => [project], [project]);
  const lookup = useLookup(workspace.id, projects);
  const moreId = useId();

  // What someone typed survives closing the dialog. Given text does so once it was edited, unless
  // another text waits already.
  const given = options.title !== undefined || options.description !== undefined;
  const [typed, setTyped, typedSent] = useDraft<Text>("new-issue");
  const [free] = useState(typed === null);
  const [own, setOwn] = useState<Text>({
    title: options.title ?? "",
    description: options.description ?? "",
  });
  const text = given ? own : (typed ?? { title: "", description: "" });
  const setText = (change: Partial<Text>) => {
    const next = { ...text, ...change };
    if (given) setOwn(next);
    if (!given || free) setTyped(next.title || next.description ? next : null);
  };

  const [chosen, setValues] = useState(() => startValues(options, project));
  const [fields, setFields] = useState<Record<string, FieldValue>>({});
  const [estimate, setEstimate] = useState("");
  const [valuesOf, setValuesOf] = useState(project.id);
  const [more, setMore] = useState(false);
  const [round, setRound] = useState(0);
  const [tried, setTried] = useState(false);
  let values = chosen;
  if (valuesOf !== project.id) {
    // Another project has other statuses, types and fields.
    values = { ...startValues(options, project), priority: chosen.priority };
    setValuesOf(project.id);
    setValues(values);
    setFields({});
  }
  const change = (next: Partial<Values>) => setValues((current) => ({ ...current, ...next }));

  const status = project.statuses.find((item) => item.id === values.status_id);
  const type = project.types.find((item) => item.id === values.type_id);
  const labels = lookup.labels({ label_ids: values.label_ids ?? [] });
  const required = project.fields.filter((field) => field.required);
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

  const submit = () => {
    setTried(true);
    if (!ready || create.isPending) return;
    create.mutate(
      {
        ...values,
        parent_id: type?.level === "epic" ? undefined : values.parent_id,
        projectId: project.id,
        title: text.title.trim(),
        description: text.description,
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
          if (given) setOwn((now) => (now === text ? { title: "", description: "" } : now));
          if (typed) typedSent(typed);
          setTried(false);
          setRound((count) => count + 1);
          onCreated(issue, more);
        },
      },
    );
  };

  /** Files wait in the workspace until the issue that shows them is saved. */
  const { upload } = useDraftUpload(workspace.id);

  return (
    <form
      onSubmit={(event: FormEvent) => {
        event.preventDefault();
        submit();
      }}
      onKeyDown={(event) => {
        if (event.key !== "Enter" || !(event.metaKey || event.ctrlKey)) return;
        if (event.defaultPrevented) return;
        event.preventDefault();
        submit();
      }}
      className="grid min-h-0 grid-rows-[minmax(0,1fr)_auto] gap-4"
    >
      <div className="-mx-4 grid content-start gap-3 overflow-y-auto px-4">
        <div className="flex min-w-0 gap-2">
          {picker}
          <TypePicker
            project={project}
            value={values.type_id ?? ""}
            onChange={(type_id) => change({ type_id })}
            trigger={
              <Button
                type="button"
                variant="outline"
                className="min-w-0 font-normal"
                aria-label={`${t("issues.field.type")}: ${type?.name ?? t("common.none")}`}
              >
                {type && <IssueTypeIcon type={type} decorative />}
                <span className="truncate">{type?.name}</span>
              </Button>
            }
          />
        </div>
        <div className="grid gap-1">
          <Input
            key={round}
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
          value={text.description}
          onChange={(description) => setText({ description })}
          onUpload={upload}
          workspaceId={workspace.id}
          placeholder={t("issues.description.placeholder")}
        />
        <div className="grid gap-x-6 gap-y-1 sm:grid-cols-2">
          <Property label={t("issues.field.status")}>
            <StatusPicker
              free
              project={project}
              value={values.status_id ?? ""}
              onChange={(status_id) => change({ status_id })}
              trigger={
                <Choice label={t("issues.field.status")} text={status?.name}>
                  {status && <StatusIcon status={status} decorative />}
                </Choice>
              }
            />
          </Property>
          <Property label={t("issues.field.priority")}>
            <PriorityPicker
              value={values.priority ?? "none"}
              onChange={(priority) => change({ priority })}
              trigger={
                <Choice
                  label={t("issues.field.priority")}
                  text={t(`common.priority.${values.priority ?? "none"}`)}
                >
                  <PriorityIcon priority={values.priority ?? "none"} decorative />
                </Choice>
              }
            />
          </Property>
          <Property label={t("issues.field.assignee")}>
            <UserPicker
              workspaceId={workspace.id}
              label={t("issues.field.assignee")}
              value={values.assignee_id ?? null}
              onChange={(id) => change({ assignee_id: id ?? undefined })}
              className="w-full"
            />
          </Property>
          <Property label={t("issues.field.labels")}>
            <LabelPicker
              value={values.label_ids ?? []}
              onChange={(label_ids) => change({ label_ids })}
              trigger={
                <Choice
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
          {type?.level !== "epic" && (
            <Property label={t("issues.field.parent")}>
              <ParentChoice
                project={project}
                value={values.parent_id}
                onChange={(parent_id) => change({ parent_id })}
              />
            </Property>
          )}
          <Property label={t("issues.field.start")}>
            <DatePicker
              label={t("issues.field.start")}
              value={values.start_date ?? null}
              onChange={(day) => change({ start_date: day ?? undefined })}
              trigger={
                <Choice
                  label={t("issues.field.start")}
                  text={values.start_date && formatDay(values.start_date)}
                />
              }
            />
          </Property>
          <Property label={t("issues.field.due")}>
            <DatePicker
              label={t("issues.field.due")}
              placeholder={t("common.none")}
              value={values.due_date ?? null}
              onChange={(day) => change({ due_date: day ?? undefined })}
              trigger={
                <Choice
                  label={t("issues.field.due")}
                  text={values.due_date && formatDay(values.due_date)}
                />
              }
            />
          </Property>
          <Property label={t("issues.field.repeat")}>
            <RepeatPicker
              value={values.recurrence ?? null}
              onChange={(rule) => change({ recurrence: rule || undefined })}
              trigger={
                <Choice
                  label={t("issues.field.repeat")}
                  text={repeatText(values.recurrence ?? null) ?? undefined}
                />
              }
            />
          </Property>
          <Property label={t("issues.field.estimate")}>
            <Input
              inputMode="decimal"
              aria-label={t("issues.field.estimate")}
              aria-invalid={estimateInvalid}
              placeholder={t("common.none")}
              value={estimate}
              onChange={(event) => setEstimate(event.target.value)}
            />
          </Property>
          {required.map((field) => (
            <Property key={field.id} label={field.name}>
              <FieldInput
                editable
                field={field}
                value={fieldValue(field.id, field.default_value)}
                lookup={lookup}
                onChange={(value) => setFields((current) => ({ ...current, [field.id]: value }))}
              />
            </Property>
          ))}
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
        {datesInvalid && (
          <p role="alert" className="text-destructive">
            {t("planning.dates.order")}
          </p>
        )}
        <FormError error={create.error} />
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
        <Button
          type="submit"
          pending={create.isPending}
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

/** The button of a picker. Shows "None" while nothing is chosen. */
function Choice({
  label,
  text,
  children,
  ...props
}: { label: string; text: string | undefined } & Omit<
  ComponentProps<typeof Button>,
  "aria-label"
>) {
  const shown = text ?? t("common.none");
  return (
    <Button
      type="button"
      variant="outline"
      aria-label={`${label}: ${shown}`}
      className={`w-full min-w-0 justify-start font-normal ${text ? "" : "text-muted-foreground"}`}
      {...props}
    >
      {children}
      <span className="truncate">{shown}</span>
    </Button>
  );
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
      trigger={<Choice label={t("issues.field.sprint")} text={sprint?.name} />}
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
        <Choice
          label={label}
          text={value && parent ? `${parent.key} ${parent.title}` : undefined}
        />
      }
    />
  );
}
