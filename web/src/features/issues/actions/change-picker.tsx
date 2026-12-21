import type { ReactElement } from "react";
import type { BulkIssues, Issue, Priority, ProjectDetail } from "@/api/types";
import { DatePicker } from "@/components/date-picker";
import { UserPicker } from "@/components/user-picker";
import { commonLabelIds, labelChange } from "@/features/issue-extras";
import type { PopupProps } from "@/hooks/use-popup";
import { t } from "@/i18n";
import { canChangeStatus } from "../lookup";
import { OptionPicker } from "../picker";
import { LabelPicker, priorityOptions, SprintPicker, statusOptions } from "../property-pickers";
import type { ChangeAction } from "./list";

/** What can be changed on many issues at once. */
export type IssueChange = Extract<BulkIssues, { change: unknown }>["change"];

interface ChangePickerProps extends PopupProps {
  action: ChangeAction;
  /** Only issues that the person can change. */
  issues: Issue[];
  /** The project they share. Statuses and sprints belong to one project. */
  project: ProjectDetail | undefined;
  workspaceId: string;
  onChange: (change: IssueChange) => void;
  trigger: ReactElement;
}

/** The value that all have, or undefined when they differ. */
function common<Value>(issues: Issue[], read: (issue: Issue) => Value): Value | undefined {
  const values = new Set(issues.map(read));
  return values.size === 1 ? [...values][0] : undefined;
}

/** Chooses one value for one or many issues. A value they already share is marked. */
export function ChangePicker({
  action,
  issues,
  project,
  workspaceId,
  onChange,
  ...popup
}: ChangePickerProps) {
  switch (action) {
    case "status": {
      if (!project) return null;
      const current = common(issues, (issue) => issue.status_id);
      return (
        <OptionPicker
          label={t("issues.field.status")}
          options={statusOptions(project).filter((option) =>
            issues.every((issue) => canChangeStatus(project, issue.status_id, option.value)),
          )}
          value={current ? [current] : []}
          onChange={([status]) => status !== current && onChange({ status_id: status })}
          {...popup}
        />
      );
    }
    case "priority": {
      const current = common(issues, (issue) => issue.priority);
      return (
        <OptionPicker
          label={t("issues.field.priority")}
          options={priorityOptions()}
          value={current ? [current] : []}
          onChange={([priority]) =>
            priority !== current && onChange({ priority: priority as Priority })
          }
          {...popup}
        />
      );
    }
    case "assignee": {
      const current = common(issues, (issue) => issue.assignee_id);
      return (
        <UserPicker
          workspaceId={workspaceId}
          value={current}
          onChange={(id) => id !== current && onChange({ assignee_id: id ?? "" })}
          label={t("issues.field.assignee")}
          {...popup}
        />
      );
    }
    case "labels": {
      // Each issue keeps the labels that the others do not have.
      const current = commonLabelIds(issues);
      return (
        <LabelPicker
          value={current}
          onChange={(next) => onChange(labelChange(current, next))}
          {...popup}
        />
      );
    }
    case "due": {
      const current = common(issues, (issue) => issue.due_date);
      return (
        <DatePicker
          label={t("issues.field.due")}
          value={current ?? null}
          onChange={(day) => day !== current && onChange({ due_date: day ?? "" })}
          {...popup}
        />
      );
    }
    case "sprint":
      if (!project) return null;
      return (
        <SprintPicker
          projectId={project.id}
          value={common(issues, (issue) => issue.sprint_id)}
          onChange={(id) => onChange({ sprint_id: id })}
          {...popup}
        />
      );
  }
}
