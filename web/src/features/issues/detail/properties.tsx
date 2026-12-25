import { Link } from "@tanstack/react-router";
import { ArrowRight, CircleSlash } from "lucide-react";
import { Fragment, type ReactNode, useState } from "react";
import { useProjectRepos } from "@/api/git";
import type { IssueUpdate } from "@/api/issues";
import { useReleases, useSprints } from "@/api/planning";
import { checksIssues, useProjectStandards } from "@/api/standards";
import type { IssueDetail, IssueInput, ProjectDetail } from "@/api/types";
import { DatePicker } from "@/components/date-picker";
import { IssueTypeIcon, PriorityIcon, StatusIcon } from "@/components/issue-icons";
import { LabelBadge } from "@/components/label-badge";
import { PersonName } from "@/components/person-name";
import { RelativeTime } from "@/components/relative-time";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { UserPicker } from "@/components/user-picker";
import { useWorkspace } from "@/features/shell";
import { standardOf } from "@/features/standards";
import { t } from "@/i18n";
import { creditName } from "@/lib/credit";
import { formatDay, formatNumber } from "@/lib/format";
import { persisted } from "@/lib/persisted";
import { personName } from "@/lib/person";
import { cn } from "@/lib/utils";
import { formatElapsed } from "../duration";
import type { Lookup } from "../lookup";
import { factGroupClass, factsClass } from "../measures";
import { OptionPicker } from "../picker";
import {
  type IssueChoice,
  IssuePicker,
  LabelPicker,
  PriorityPicker,
  ReleasePicker,
  SprintPicker,
  StatusPicker,
  TypePicker,
} from "../property-pickers";
import { daysOf, daysText, type When, whenChange, whenOf, withDue, withStart } from "../when";
import { DurationPicker } from "../when-field";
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

/** Whether the facts without a value are listed too. */
const emptyFields = persisted("issue-empty-fields", false);

interface Fact {
  /** What a change of the issue calls it. */
  name: string;
  /** Has no value. Such facts are folded away. */
  empty?: boolean;
  /** Has to be filled in or is worth asking for, so it stays in sight without a value. */
  required?: boolean;
  content: ReactNode;
}

/** The facts of an issue in groups: what changes daily, the planning, own fields, its past. */
export function Properties({ issue, project, lookup, editable, onUpdate }: PropertiesProps) {
  const showEmpty = emptyFields.use();
  /** What was changed here stays in its place, also when it was emptied. */
  const [touched, setTouched] = useState<string[]>([]);
  const change = (input: IssueInput) => {
    const names = input.fields ? Object.keys(input.fields).map(fieldName) : Object.keys(input);
    setTouched((before) => [...before, ...names]);
    onUpdate({ id: issue.id, ...input });
  };
  const standards = useProjectStandards(checksIssues(project) ? project.id : undefined).data;
  const asked = standardOf(issue, project, standards).fields;
  const status = lookup.status(issue);
  const type = lookup.type(issue);
  const labels = lookup.labels(issue);
  const releases = useReleases(project.id).data ?? [];
  const repos = useProjectRepos(project.id).data ?? [];
  const person = (id: string | null) => {
    if (!id) return null;
    const found = lookup.user(id);
    return found ? personName(found) : t("common.unknownUser");
  };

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
  const assignee = lookup.user(issue.assignee_id);
  const assigneeIcon = <UserAvatar user={assignee} size="xs" decorative />;
  const assigneeValue = (
    <Value
      label={t("issues.field.assignee")}
      text={person(issue.assignee_id) || t("common.userPicker.unassigned")}
      icon={assigneeIcon}
      editable={editable}
      nowrap
    >
      {assignee ? (
        <>
          {assigneeIcon}
          <PersonName user={assignee} owner={lookup.owner(assignee.id)?.short} />
        </>
      ) : undefined}
    </Value>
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

  const always: Fact[] = [
    {
      name: "status_id",
      content: (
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
      ),
    },
    {
      name: "assignee_id",
      content: (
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
      ),
    },
    {
      name: "priority",
      content: (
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
      ),
    },
    {
      name: "label_ids",
      content: (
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
      ),
    },
  ];
  const planning: Fact[] = [
    {
      name: "type_id",
      content: (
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
      ),
    },
  ];
  if (type?.level !== "epic") {
    planning.push({
      name: "parent_id",
      empty: !issue.parent_id,
      required: type?.level === "subtask",
      content: (
        <ParentProperty
          issue={issue}
          project={project}
          required={type?.level === "subtask"}
          editable={editable}
          onChange={(parent) => change({ parent_id: parent?.id ?? "" })}
        />
      ),
    });
  }
  if (project.sprints_enabled || issue.sprint_id) {
    planning.push({
      name: "sprint_id",
      empty: !issue.sprint_id,
      content: <SprintProperty issue={issue} editable={editable} onChange={change} />,
    });
  }
  const when = whenOf(issue);
  const days = daysOf(when);
  const setWhen = (next: When) => change(whenChange(when, next));
  // Work that is still to be done always shows when it happens, also when nobody has said so yet.
  const dated = editable && issue.resolved_at === null;
  const working = status?.category === "in_progress";
  const durationValue = (
    <Value
      label={t("issues.when.duration")}
      text={days === null ? null : daysText(days)}
      editable={editable}
      className="tabular-nums"
    />
  );
  planning.push(
    {
      name: "release_ids",
      // Folded only in projects that have no releases.
      empty: releases.length === 0,
      content: (
        <Property label={t("issues.field.releases")} field="release_ids">
          <ReleaseValue issue={issue} project={project} editable={editable} onChange={change} />
        </Property>
      ),
    },
    {
      name: "start_date",
      empty: !issue.start_date,
      required: dated,
      content: (
        <DateProperty
          label={t("issues.field.start")}
          field="start_date"
          value={issue.start_date}
          offer={working ? t("issues.when.setStart") : undefined}
          editable={editable}
          onChange={(day) => setWhen(withStart(when, day))}
        />
      ),
    },
    {
      name: "due_date",
      empty: !issue.due_date,
      required: dated,
      content: (
        <DateProperty
          label={t("issues.field.due")}
          field="due_date"
          value={issue.due_date}
          offer={working ? t("issues.when.setDue") : undefined}
          note={lookup.isOverdue(issue) ? t("issues.mark.overdue") : undefined}
          editable={editable}
          onChange={(day) => setWhen(withDue(when, day))}
        />
      ),
    },
    {
      name: "duration",
      empty: days === null,
      required: dated,
      content: (
        <Property label={t("issues.when.duration")}>
          {editable ? (
            <DurationPicker value={when} onChange={setWhen} trigger={durationValue} />
          ) : (
            durationValue
          )}
        </Property>
      ),
    },
  );
  if (issue.seconds_taken !== null) {
    const label = t("issues.took.label");
    planning.push({
      name: "seconds_taken",
      content: (
        <Property label={label}>
          <Value
            label={label}
            text={formatElapsed(issue.seconds_taken)}
            editable={false}
            className="tabular-nums"
          />
        </Property>
      ),
    });
  }
  planning.push(
    {
      name: "estimate",
      empty: issue.estimate === null,
      content: (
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
      ),
    },
    {
      name: "recurrence",
      empty: !issue.recurrence,
      content: (
        <RepeatProperty
          value={issue.recurrence}
          editable={editable}
          onChange={(recurrence) => change({ recurrence })}
        />
      ),
    },
  );
  const own = project.fields.map((field): Fact => {
    const value = issue.fields[field.id];
    return {
      name: fieldName(field.id),
      empty: value === undefined || value === null || value === "" || value === false,
      required: field.required,
      content: (
        <Property label={field.name} field={fieldName(field.id)}>
          <FieldInput
            field={field}
            value={value}
            lookup={lookup}
            editable={editable}
            onChange={(next) => change({ fields: { [field.id]: next } })}
          />
        </Property>
      ),
    };
  });
  if (repos.length > 0 || issue.repo_id || issue.repo_none) {
    const repoValue = issue.repo_none ? "__none__" : (issue.repo_id ?? "");
    const repoName = issue.repo_none
      ? t("issues.field.repoNone")
      : (repos.find((r) => r.repo_id === issue.repo_id)?.name ?? null);
    const repoTrigger = (
      <Value
        label={t("issues.field.repo")}
        text={repoName || t("issues.field.repoUnset")}
        icon={
          issue.repo_none ? (
            <CircleSlash aria-hidden="true" className="size-3.5 text-muted-foreground" />
          ) : undefined
        }
        editable={editable}
      />
    );
    planning.push({
      name: "repo_id",
      empty: !issue.repo_id && !issue.repo_none && repos.length <= 1,
      content: (
        <Property label={t("issues.field.repo")}>
          {editable ? (
            <OptionPicker
              label={t("issues.field.repo")}
              value={repoValue ? [repoValue] : []}
              options={[
                ...repos.map((r) => ({ value: r.repo_id, label: r.name })),
                {
                  value: "__none__",
                  label: t("issues.field.repoNone"),
                  icon: <CircleSlash aria-hidden="true" className="text-muted-foreground" />,
                },
              ]}
              onChange={([next]) => {
                if (!next) return;
                if (next === "__none__") change({ repo_none: true });
                else change({ repo_id: next, repo_none: false });
              }}
              trigger={repoTrigger}
            />
          ) : (
            repoTrigger
          )}
        </Property>
      ),
    });
  }
  if (issue.active_branch) {
    planning.push({
      name: "active_branch",
      content: (
        <Property label={t("issues.field.activeBranch")}>
          <code className="truncate font-mono text-xs">{issue.active_branch}</code>
        </Property>
      ),
    });
  }
  if (project.agents_plans === "above" || issue.plan_person) {
    planning.push({
      name: "plan_person",
      empty: !issue.plan_person,
      content: (
        <Property label={t("issues.field.planPerson")}>
          <OptionPicker
            label={t("issues.field.planPerson")}
            value={[issue.plan_person ? "person" : "default"]}
            options={[
              { value: "default", label: t("issues.field.planPerson.default") },
              { value: "person", label: t("issues.field.planPerson.person") },
            ]}
            onChange={([next]) => {
              if (!next || !editable) return;
              change({ plan_person: next === "person" });
            }}
            trigger={
              <Value
                label={t("issues.field.planPerson")}
                text={t(
                  issue.plan_person
                    ? "issues.field.planPerson.person"
                    : "issues.field.planPerson.default",
                )}
                editable={editable}
              />
            }
          />
        </Property>
      ),
    });
  }
  const past: Fact[] = [
    {
      name: "reporter_id",
      content: (() => {
        const reporter = lookup.user(issue.reporter_id);
        const icon = <UserAvatar user={reporter} size="xs" decorative />;
        return (
          <Property label={t("issues.field.reporter")}>
            <Value
              label={t("issues.field.reporter")}
              text={creditName(reporter, issue.imported_name)}
              icon={icon}
              editable={false}
              nowrap
            >
              {reporter ? (
                <>
                  {icon}
                  <PersonName user={reporter} owner={lookup.owner(reporter.id)?.short} />
                </>
              ) : undefined}
            </Value>
          </Property>
        );
      })(),
    },
    {
      name: "created_at",
      content: <TimeProperty label={t("issues.field.created")} value={issue.created_at} />,
    },
    {
      name: "updated_at",
      content: <TimeProperty label={t("issues.field.updated")} value={issue.updated_at} />,
    },
  ];

  const folds = (fact: Fact) =>
    fact.empty &&
    !fact.required &&
    !touched.includes(fact.name) &&
    !asked.some((name) => name === fact.name);
  const groups = [always, planning, own, past];
  const count = groups.flat().filter(folds).length;
  return (
    <div data-print-facts="" className={factsClass}>
      {groups.map((group, index) => {
        const shown = showEmpty ? group : group.filter((fact) => !folds(fact));
        if (shown.length === 0) return null;
        return (
          <div
            // biome-ignore lint/suspicious/noArrayIndexKey: the groups never change places
            key={index}
            data-print-fact-group=""
            className={factGroupClass}
          >
            {shown.map((fact) => (
              <Fragment key={fact.name}>{fact.content}</Fragment>
            ))}
          </div>
        );
      })}
      {count > 0 && (
        <Button
          variant="ghost"
          size="sm"
          edge="start"
          aria-expanded={showEmpty}
          className="-mt-2 justify-self-start text-muted-foreground print:hidden"
          onClick={() => emptyFields.set(!showEmpty)}
        >
          {showEmpty ? t("issues.fields.hideEmpty") : t("issues.fields.showEmpty", { count })}
        </Button>
      )}
    </div>
  );
}

/** What standards, the history and the screen call a field of the project. */
const fieldName = (id: string) => `field:${id}`;

function TimeProperty({ label, value }: { label: string; value: number }) {
  return (
    <Property label={label}>
      <Value label={label} text={null} editable={false}>
        <RelativeTime value={value} />
      </Value>
    </Property>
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
  onChange: (parent: IssueChoice | null) => void;
}) {
  const label = t("issues.field.parent");
  const value = (
    <Value
      label={label}
      text={
        issue.parent
          ? `${issue.parent.key} ${issue.parent.title}`
          : // It is on its way.
            issue.parent_id && ""
      }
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
  project,
  editable,
  onChange,
}: {
  issue: IssueDetail;
  project: ProjectDetail;
  editable: boolean;
  onChange: (input: IssueInput) => void;
}) {
  const workspace = useWorkspace();
  const releases = useReleases(issue.project_id).data ?? [];
  const chosen = releases.filter((release) => issue.release_ids.includes(release.id));
  const [only] = chosen.length === 1 ? chosen : [];
  const value = (
    <Value
      label={t("issues.field.releases")}
      text={chosen.map((release) => release.name).join(", ") || null}
      editable={editable}
    />
  );
  const params = { slug: workspace.slug, projectKey: project.key };
  return (
    <div className="flex items-start gap-2">
      <div className="min-w-0 flex-1">
        {editable ? (
          <ReleasePicker
            projectId={issue.project_id}
            value={issue.release_ids}
            onChange={(release_ids) => onChange({ release_ids })}
            trigger={value}
          />
        ) : (
          value
        )}
      </div>
      {chosen.length > 0 && (
        <Button
          variant="ghost"
          size="icon-sm"
          edge="end"
          className="my-0.5 text-muted-foreground print:hidden"
          asChild
        >
          <Link
            {...(only
              ? {
                  to: "/w/$slug/p/$projectKey/releases/$releaseId",
                  params: { ...params, releaseId: only.id },
                }
              : { to: "/w/$slug/p/$projectKey/releases", params })}
            aria-label={
              only ? t("issues.release.open", { name: only.name }) : t("issues.release.openAll")
            }
          >
            <ArrowRight aria-hidden="true" />
          </Link>
        </Button>
      )}
    </div>
  );
}

function DateProperty({
  label,
  field,
  value,
  offer,
  note,
  editable,
  onChange,
}: {
  label: string;
  field: string;
  value: string | null;
  /** What choosing a date is called where one is worth having. */
  offer?: string;
  /** Follows a date that needs attention. */
  note?: string;
  editable: boolean;
  onChange: (day: string | null) => void;
}) {
  const text = value && (note ? `${formatDay(value)}, ${note}` : formatDay(value));
  const button = (
    <Value
      label={label}
      text={text}
      offer={editable ? offer : undefined}
      editable={editable}
      className={cn("tabular-nums", note && "text-destructive hover:text-destructive")}
    />
  );
  return (
    <Property label={label} field={field}>
      {editable ? (
        <DatePicker label={label} value={value} onChange={onChange} trigger={button} />
      ) : (
        button
      )}
    </Property>
  );
}
