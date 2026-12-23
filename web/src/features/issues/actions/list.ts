import {
  AlarmClock,
  Archive,
  ArchiveRestore,
  ArrowRightLeft,
  CalendarDays,
  CircleDashed,
  CircleUserRound,
  Copy,
  CopyCheck,
  FileText,
  GitBranch,
  Hash,
  IterationCw,
  LayoutTemplate,
  Link2,
  type LucideIcon,
  SignalHigh,
  Tag,
  Trash2,
  Type,
} from "lucide-react";
import { canWriteProject } from "@/api/projects";
import type { Issue, ProjectDetail } from "@/api/types";
import { t } from "@/i18n";
import type { ShortcutId } from "@/lib/shortcuts";
import { useProjectDetails } from "../lookup";

/** Actions that let the person choose a new value. */
export type ChangeAction = "status" | "priority" | "assignee" | "labels" | "due" | "sprint";
export type CopyAction = "copyLink" | "copyKey" | "copyTitle" | "copyBranch" | "copyMarkdown";
export type IssueActionId =
  | ChangeAction
  | CopyAction
  | "duplicate"
  | "duplicateOf"
  | "remind"
  | "template"
  | "transfer"
  | "archive"
  | "unarchive"
  | "trash";

export interface IssueAction {
  id: IssueActionId;
  label: string;
  icon: LucideIcon;
  shortcut?: ShortcutId;
  destructive?: boolean;
}

type FindProject = (issue: Issue) => ProjectDetail | undefined;

/** The project of all these issues, or undefined when they are from several. */
export function sharedProject(issues: Issue[], find: FindProject): ProjectDetail | undefined {
  const [first] = issues;
  if (!first || issues.some((issue) => issue.project_id !== first.project_id)) return undefined;
  return find(first);
}

export function writableIssues(issues: Issue[], find: FindProject): Issue[] {
  return issues.filter((issue) => {
    const project = find(issue);
    return project !== undefined && canWriteProject(project) && issue.deleted_at === null;
  });
}

/**
 * Everything that can be done with these issues, in groups. The menus of cards, rows and open
 * issues and the command menu show this list. Changes are for the issues the person can write.
 */
export function issueActions(issues: Issue[], find: FindProject): IssueAction[][] {
  const editable = writableIssues(issues, find);
  const single = issues.length === 1;
  const project = sharedProject(editable, find);
  const archived = editable.every((issue) => issue.archived_at !== null);

  const change: (IssueAction | false | undefined)[] = [
    project && {
      id: "status",
      label: t("shortcuts.status"),
      icon: CircleDashed,
      shortcut: "status",
    },
    { id: "priority", label: t("shortcuts.priority"), icon: SignalHigh, shortcut: "priority" },
    {
      id: "assignee",
      label: t("shortcuts.assignee"),
      icon: CircleUserRound,
      shortcut: "assignee",
    },
    { id: "labels", label: t("shortcuts.labels"), icon: Tag, shortcut: "labels" },
    { id: "due", label: t("shortcuts.due"), icon: CalendarDays, shortcut: "due" },
    project?.sprints_enabled && {
      id: "sprint",
      label: t("issues.action.sprint"),
      icon: IterationCw,
    },
    single && { id: "duplicateOf", label: t("issues.action.duplicateOf"), icon: CopyCheck },
  ];
  // Changes nothing for others, so readers have it too.
  const own: (IssueAction | false)[] = [
    single &&
      issues[0]?.deleted_at === null && {
        id: "remind",
        label: t("planning.remind.open"),
        icon: AlarmClock,
      },
    { id: "copyLink", label: t("issues.action.copyLink"), icon: Link2 },
    { id: "copyKey", label: t("issues.action.copyKey"), icon: Hash },
    { id: "copyTitle", label: t("issues.action.copyTitle"), icon: Type },
    single && { id: "copyBranch", label: t("issues.action.copyBranch"), icon: GitBranch },
    single && { id: "copyMarkdown", label: t("issues.action.copyMarkdown"), icon: FileText },
  ];
  const whole: (IssueAction | false)[] = [
    single && { id: "duplicate", label: t("extras.duplicate.action"), icon: Copy },
    single && { id: "template", label: t("issues.template.save"), icon: LayoutTemplate },
    single && { id: "transfer", label: t("issues.action.transfer"), icon: ArrowRightLeft },
    archived
      ? { id: "unarchive", label: t("issues.action.unarchive"), icon: ArchiveRestore }
      : { id: "archive", label: t("issues.action.archive"), icon: Archive },
    { id: "trash", label: t("issues.action.trash"), icon: Trash2, destructive: true },
  ];
  return (editable.length > 0 ? [change, own, whole] : [own]).map((group) =>
    group.filter((action) => action !== false && action !== undefined),
  );
}

/** The same list for a menu. It grows when a project that was not loaded yet arrives. */
export function useIssueActions(issues: Issue[]): IssueAction[][] {
  const projects = useProjectDetails(issues.map((issue) => issue.project_id));
  return issueActions(issues, (issue) => projects.find(({ id }) => id === issue.project_id));
}
