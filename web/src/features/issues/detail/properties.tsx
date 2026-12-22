import type { IssueUpdate } from "@/api/issues";
import { useReleases, useSprints } from "@/api/planning";
import type { Issue, IssueDetail, IssueInput, ProjectDetail } from "@/api/types";
import { DatePicker } from "@/components/date-picker";
import { IssueTypeIcon, PriorityIcon, StatusIcon } from "@/components/issue-icons";
import { LabelBadge } from "@/components/label-badge";
import { UserAvatar } from "@/components/user-avatar";
import { UserPicker } from "@/components/user-picker";
import { t } from "@/i18n";
import { formatDay, formatNumber } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { Lookup } from "../lookup";
import {
  IssuePicker,
  LabelPicker,
  PriorityPicker,
  ReleasePicker,
  SprintPicker,
  StatusPicker,
  TypePicker,
} from "../property-pickers";
import { FieldInput } from "./field-input";
import { InlineInput, Property, readNumber, Value } from "./parts";
import { RepeatProperty } from "./repeat";

interface PropertiesProps {
  issue: IssueDetail;
  project: ProjectDetail;
  lookup: Lookup;
  editable: boolean;
  onUpdate: (input: IssueUpdate) => void;
}

export function Properties({ issue, project, lookup, editable, onUpdate }: PropertiesProps) {
  const change = (input: IssueInput) => onUpdate({ id: issue.id, ...input });
  const status = lookup.status(issue);
  const type = lookup.type(issue);
  const labels = lookup.labels(issue);
  const releases = useReleases(project.id).data ?? [];
  const person = (id: string | null) => id && (lookup.user(id)?.name ?? t("common.unknownUser"));

  const statusValue = (
    <Value
      label={t("issues.field.status")}
      text={status?.name ?? null}
      icon={status && <StatusIcon status={status} decorative />}
      editable={editable}
    />
  );
  const typeValue = (
    <Value
      label={t("issues.field.type")}
      text={type?.name ?? null}
      icon={type && <IssueTypeIcon type={type} decorative />}
      editable={editable}
    />
  );
  const priorityValue = (
    <Value
      label={t("issues.field.priority")}
      text={t(`common.priority.${issue.priority}`)}
      icon={<PriorityIcon priority={issue.priority} decorative />}
      editable={editable}
    />
  );
  const assigneeValue = (
    <Value
      label={t("issues.field.assignee")}
      text={person(issue.assignee_id) || t("common.userPicker.unassigned")}
      icon={<UserAvatar user={lookup.user(issue.assignee_id)} size="xs" decorative />}
      editable={editable}
    />
  );
  const labelsValue = (
    <Value
      label={t("issues.field.labels")}
      text={labels.map((label) => label.name).join(", ") || null}
      editable={editable}
      className="flex-wrap"
    >
      {labels.length > 0
        ? labels.map((label) => <LabelBadge key={label.id} label={label} />)
        : undefined}
    </Value>
  );

  return (
    // Two columns where the facts stand above the text and there is room, one beside it.
    <div className="grid grid-cols-1 content-start gap-x-8 gap-y-0.5 @lg:grid-cols-2 @4xl:grid-cols-1">
      <Property label={t("issues.field.status")} field="status_id">
        {editable ? (
          <StatusPicker
            project={project}
            value={issue.status_id}
            onChange={(status_id) => change({ status_id })}
            trigger={statusValue}
          />
        ) : (
          statusValue
        )}
      </Property>
      <Property label={t("issues.field.priority")} field="priority">
        {editable ? (
          <PriorityPicker
            value={issue.priority}
            onChange={(priority) => change({ priority })}
            trigger={priorityValue}
          />
        ) : (
          priorityValue
        )}
      </Property>
      <Property label={t("issues.field.assignee")} field="assignee_id">
        {editable ? (
          <UserPicker
            workspaceId={lookup.workspaceId}
            value={issue.assignee_id}
            onChange={(id) => change({ assignee_id: id ?? "" })}
            label={t("issues.field.assignee")}
            trigger={assigneeValue}
          />
        ) : (
          assigneeValue
        )}
      </Property>
      <Property label={t("issues.field.labels")} field="label_ids">
        {editable ? (
          <LabelPicker
            value={issue.label_ids}
            onChange={(label_ids) => change({ label_ids })}
            trigger={labelsValue}
          />
        ) : (
          labelsValue
        )}
      </Property>
      <Property label={t("issues.field.type")}>
        {editable ? (
          <TypePicker
            project={project}
            value={issue.type_id}
            onChange={(type_id) => change({ type_id })}
            trigger={typeValue}
          />
        ) : (
          typeValue
        )}
      </Property>
      {type?.level !== "epic" && (
        <ParentProperty
          issue={issue}
          project={project}
          required={type?.level === "subtask"}
          editable={editable}
          onChange={(parent) => change({ parent_id: parent?.id ?? "" })}
        />
      )}
      {(project.sprints_enabled || issue.sprint_id) && (
        <SprintProperty issue={issue} editable={editable} onChange={change} />
      )}
      <DateProperty
        label={t("issues.field.start")}
        field="start_date"
        value={issue.start_date}
        editable={editable}
        onChange={(start_date) => change({ start_date })}
      />
      <DateProperty
        label={t("issues.field.due")}
        field="due_date"
        value={issue.due_date}
        note={lookup.isOverdue(issue) ? t("issues.mark.overdue") : undefined}
        editable={editable}
        onChange={(due_date) => change({ due_date })}
      />
      <RepeatProperty
        value={issue.recurrence}
        editable={editable}
        onChange={(recurrence) => change({ recurrence })}
      />
      <Property label={t("issues.field.estimate")} field="estimate">
        {editable ? (
          <InlineInput
            numeric
            label={t("issues.field.estimate")}
            value={issue.estimate === null ? "" : String(issue.estimate)}
            onSave={(text) => change({ estimate: text ? Math.max(0, readNumber(text)) : 0 })}
          />
        ) : (
          <Value
            label={t("issues.field.estimate")}
            text={issue.estimate === null ? null : formatNumber(issue.estimate)}
            editable={false}
          />
        )}
      </Property>
      {releases.length > 0 && (
        <Property label={t("issues.field.releases")}>
          <ReleaseValue issue={issue} editable={editable} onChange={change} />
        </Property>
      )}
      {project.fields.map((field) => (
        <Property key={field.id} label={field.name} field={`field:${field.id}`}>
          <FieldInput
            field={field}
            value={issue.fields[field.id]}
            lookup={lookup}
            editable={editable}
            onChange={(value) => change({ fields: { [field.id]: value } })}
          />
        </Property>
      ))}
      <Property label={t("issues.field.reporter")}>
        <Value
          label={t("issues.field.reporter")}
          text={person(issue.reporter_id) || t("common.unknownUser")}
          icon={<UserAvatar user={lookup.user(issue.reporter_id)} size="xs" decorative />}
          editable={false}
        />
      </Property>
    </div>
  );
}

function ParentProperty({
  issue,
  project,
  required,
  editable,
  onChange,
}: {
  issue: IssueDetail;
  project: ProjectDetail;
  required: boolean;
  editable: boolean;
  onChange: (parent: Issue | null) => void;
}) {
  const label = t("issues.field.parent");
  const value = (
    <Value
      label={label}
      text={issue.parent && `${issue.parent.key} ${issue.parent.title}`}
      editable={editable}
    />
  );
  const parents = project.types.filter((type) => type.level !== "subtask");
  return (
    <Property label={label}>
      {editable ? (
        <IssuePicker
          label={label}
          query={{ project_id: project.id, type_id: parents.map((type) => type.id) }}
          exclude={[issue.id, ...issue.children.map((child) => child.id)]}
          noneLabel={required ? undefined : t("issues.none.parent")}
          onSelect={onChange}
          trigger={value}
        />
      ) : (
        value
      )}
    </Property>
  );
}

function SprintProperty({
  issue,
  editable,
  onChange,
}: {
  issue: IssueDetail;
  editable: boolean;
  onChange: (input: IssueInput) => void;
}) {
  const label = t("issues.field.sprint");
  const sprints = useSprints(issue.project_id);
  const sprint = sprints.data?.find((item) => item.id === issue.sprint_id);
  const value = <Value label={label} text={sprint?.name ?? null} editable={editable} />;
  return (
    <Property label={label} field="sprint_id">
      {editable ? (
        <SprintPicker
          projectId={issue.project_id}
          value={issue.sprint_id}
          onChange={(sprint_id) => onChange({ sprint_id })}
          trigger={value}
        />
      ) : (
        value
      )}
    </Property>
  );
}

function ReleaseValue({
  issue,
  editable,
  onChange,
}: {
  issue: IssueDetail;
  editable: boolean;
  onChange: (input: IssueInput) => void;
}) {
  const releases = useReleases(issue.project_id).data ?? [];
  const names = releases
    .filter((release) => issue.release_ids.includes(release.id))
    .map((release) => release.name);
  const value = (
    <Value label={t("issues.field.releases")} text={names.join(", ") || null} editable={editable} />
  );
  if (!editable) return value;
  return (
    <ReleasePicker
      projectId={issue.project_id}
      value={issue.release_ids}
      onChange={(release_ids) => onChange({ release_ids })}
      trigger={value}
    />
  );
}

function DateProperty({
  label,
  field,
  value,
  note,
  editable,
  onChange,
}: {
  label: string;
  field: string;
  value: string | null;
  /** Follows a date that needs attention. */
  note?: string;
  editable: boolean;
  onChange: (day: string) => void;
}) {
  const text = value && (note ? `${formatDay(value)}, ${note}` : formatDay(value));
  const button = (
    <Value
      label={label}
      text={text}
      editable={editable}
      className={cn("tabular-nums", note && "text-destructive hover:text-destructive")}
    />
  );
  return (
    <Property label={label} field={field}>
      {editable ? (
        <DatePicker
          label={label}
          value={value}
          onChange={(day) => onChange(day ?? "")}
          trigger={button}
        />
      ) : (
        button
      )}
    </Property>
  );
}
