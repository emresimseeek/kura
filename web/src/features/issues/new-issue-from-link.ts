import { limits } from "@/api/limits";
import type { IssueTemplate, Label, LeftOut, Member, Project, ProjectDetail } from "@/api/types";
import { parseMarkdown } from "@/components/editor/markdown/blocks";
import { commentsIn } from "@/components/editor/markdown/syntax";
import { t } from "@/i18n";
import { fold } from "@/lib/text";
import { priorities } from "./filter-values";
import type { NewIssueOptions } from "./new-issue";
import type { NewIssueLink } from "./new-link";

/** What the names in the address are looked up in. */
export interface LinkPlace {
  /** The one in the address, or the one that was used last. */
  project: ProjectDetail | undefined;
  /** The address names a project that is not there, or not open to this person. */
  unknownProject: boolean;
  labels: Label[];
  members: Member[];
  templates: IssueTemplate[];
  /** Who opens it. */
  me: string;
}

type Left =
  | LeftOut["field"]
  | "project"
  | "status"
  | "priority"
  | "template"
  | "start"
  | "due"
  | "link";

/** In a line about it, not in the field. */
const shownLength = 40;
const longestLink = 2_000;

/** Cuts between characters, also those that take two places. */
function cut(text: string, length: number): string {
  const characters = [...text];
  return characters.length > length ? characters.slice(0, length).join("") : text;
}

function findByRef<T extends { id: string; key?: string }>(items: T[], ref: string): T | undefined {
  const wanted = ref.toLowerCase();
  return items.find(
    (item) => item.id.toLowerCase() === wanted || item.key?.toLowerCase() === wanted,
  );
}

export const findProject = (projects: Project[], ref: string) => findByRef(projects, ref);

/** By ID or name. The name that is written the same wins over one that only sounds the same. */
function allNamed<T extends { id: string; name: string }>(items: T[], ref: string): T[] {
  const byId = findByRef(items, ref);
  if (byId) return [byId];
  const exact = items.filter((item) => item.name === ref);
  return exact.length > 0 ? exact : items.filter((item) => fold(item.name) === fold(ref));
}

/** Whether issues of the project can be assigned to a member. An agent needs its owner there too. */
function hasAccess(member: Member | undefined, project: ProjectDetail, members: Member[]): boolean {
  if (!member) return false;
  const { user, role, limited } = member;
  // A program works with the rights of its agent.
  if (user.program_of) {
    return hasAccess(
      members.find((item) => item.user.id === user.program_of),
      project,
      members,
    );
  }
  const open =
    role === "owner" ||
    role === "admin" ||
    project.members.some((item) => item.user_id === user.id) ||
    (!limited && project.visibility !== "private");
  if (!open || !user.owner_id) return open;
  return hasAccess(
    members.find((item) => item.user.id === user.owner_id),
    project,
    members,
  );
}

function isDay(text: string): boolean {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(text)) return false;
  const day = new Date(`${text}T00:00:00Z`);
  // 30 February would become a day in March.
  return !Number.isNaN(day.getTime()) && day.toISOString().startsWith(text);
}

const isWebAddress = (text: string) => /^https?:\/\/[^\s<>]+$/i.test(text) && URL.canParse(text);

/** What the editor does not show of a text: its comments, and the words behind the language of code. */
function hiddenIn(markdown: string) {
  let comments = false;
  const words: string[] = [];
  const visit = (part: unknown) => {
    if (typeof part !== "object" || !part) return;
    const { type, text, meta } = part as { type?: string; text?: string; meta?: string };
    if ((type === "raw" || type === "html") && !commentsIn(text ?? "").next().done) comments = true;
    if (type === "code" && meta) words.push(meta);
    Object.values(part).forEach(visit);
  };
  visit(parseMarkdown(markdown));
  return { comments, words };
}

/**
 * What the form is filled with. Nothing here is trusted: what is unknown or not allowed is left out
 * and named, and nothing is created.
 */
export function fillFromLink(link: NewIssueLink, place: LinkPlace): NewIssueOptions {
  const { project, labels, members, templates, me } = place;
  const left: string[] = [];
  const leave = (field: Left, value: string) => {
    const short = cut(value, shownLength);
    left.push(`${t(`issues.leftOut.${field}`)} ${short === value ? short : `${short}…`}`);
  };
  /** Looks one name up, and says so when nothing or more than one thing has it. */
  const find = <T extends { id: string; name: string }>(
    field: Left,
    items: T[],
    ref: string | undefined,
    fits: (item: T) => boolean = () => true,
  ): string | undefined => {
    if (!ref) return undefined;
    const [found, another] = allNamed(items, ref).filter(fits);
    if (found && !another) return found.id;
    leave(field, ref);
    return undefined;
  };
  const day = (field: "start" | "due"): string | undefined => {
    const text = link[field];
    if (!text || isDay(text)) return text;
    leave(field, text);
    return undefined;
  };

  if (place.unknownProject && link.project) leave("project", link.project);
  const typeId = find("type", project?.types ?? [], link.type);
  const statusId = find("status", project?.statuses ?? [], link.status);
  const priority = priorities.find((name) =>
    [name, fold(t(`common.priority.${name}`))].includes(fold(link.priority ?? "")),
  );
  if (link.priority && !priority) leave("priority", link.priority);
  const templateId = find("template", templates, link.template);
  const people = members.map((member) => ({ ...member.user, member }));
  const assigneeId = find(
    "assignee",
    people,
    link.assignee?.toLowerCase() === "me" ? me : link.assignee,
    ({ member }) => project !== undefined && hasAccess(member, project, members),
  );
  const names = link.labels?.split(",").map((name) => name.trim());
  const labelIds = names?.flatMap((name) => find("label", labels, name) ?? []);
  let startDate = day("start");
  const dueDate = day("due");
  if (startDate && dueDate && startDate > dueDate) {
    leave("start", startDate);
    startDate = undefined;
  }

  const notes: string[] = [];
  const shorten = (text: string, count: number, note: "titleCut" | "descriptionCut") => {
    const short = cut(text, count);
    if (short !== text) notes.push(t(`issues.link.${note}`, { count }));
    return short;
  };
  const title = shorten((link.title ?? "").replace(/\s+/g, " "), limits.title, "titleCut");
  let description = shorten(link.description ?? "", limits.linkText, "descriptionCut");
  // Whoever saves it has to see what a stranger wrote, and so does everybody who reads it later.
  if (hiddenIn(description).comments) description = description.replaceAll("<!--", "&lt;!--");
  const { words } = hiddenIn(description);
  if (words.length > 0) notes.push(t("issues.link.unseen", { text: words.join(", ") }));
  if (link.link) {
    if (link.link.length > longestLink || !isWebAddress(link.link)) leave("link", link.link);
    // Many programs share a text that holds the address already.
    else if (!description.includes(link.link)) {
      description = [description, link.link].filter(Boolean).join("\n\n");
    }
  }
  if (left.length > 0) {
    notes.unshift(t("issues.template.leftOut", { names: left.join(", ") }));
  }
  return {
    fromLink: true,
    projectId: project?.id,
    title: title || undefined,
    description: description || undefined,
    typeId,
    statusId,
    priority,
    templateId,
    assigneeId,
    labelIds: labelIds && labelIds.length > 0 ? [...new Set(labelIds)] : undefined,
    startDate,
    dueDate,
    notes,
  };
}
