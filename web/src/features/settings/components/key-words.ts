import type { ApiKey, ApiKeyCall } from "@/api/types";
import { getLocale, t } from "@/i18n";
import type { en } from "@/i18n/en";

// What a key did, in plain words. Each call is a verb and what it was done to, in texts of their own:
// "Read {what}" and "the issues of {placeOf}". So a call that was refused can say "Tried to read".

type KeyTexts = keyof (typeof en)["keys"] & string;
type After<Prefix extends string> = KeyTexts extends infer Key
  ? Key extends `${Prefix}.${infer Name}`
    ? Name
    : never
  : never;
type Verb = After<"did">;
type What = After<"what">;
/** What {item} stands for when the record does not say it. */
type Kind = "issue" | "page" | "thing";
type Words = [verb: Verb, what: What, kind?: Kind];

const tools: Record<string, Words> = {
  whoami: ["check", "connection"],
  list_workspaces: ["read", "workspaces"],
  list_workspace_members: ["read", "people"],
  list_projects: ["read", "projects"],
  get_project: ["read", "settings"],
  create_project: ["create", "place"],
  update_project: ["change", "settings"],
  list_workspace_labels: ["read", "labels"],
  create_label: ["create", "label"],
  update_label: ["change", "label"],
  delete_label: ["delete", "label"],
  list_tasks: ["read", "issues"],
  get_task: ["read", "item"],
  get_task_by_ticket_id: ["read", "item"],
  create_task: ["create", "item"],
  update_task: ["change", "item"],
  update_tasks: ["change", "someIssues"],
  duplicate_task: ["copy", "item"],
  update_task_status: ["change", "status"],
  update_task_assignee: ["change", "assignee"],
  update_task_due_date: ["change", "dueDate"],
  move_task: ["move", "item"],
  claim_task: ["take", "item"],
  ask_question: ["write", "question"],
  delete_task: ["delete", "item"],
  attach_label_to_task: ["change", "itemLabels"],
  detach_label_from_task: ["change", "itemLabels"],
  create_task_relation: ["change", "relations"],
  get_task_relations: ["read", "relations"],
  delete_task_relation: ["change", "relations"],
  add_task_link: ["change", "links"],
  update_task_link: ["change", "links"],
  delete_task_link: ["change", "links"],
  list_task_activity: ["read", "history"],
  list_activity: ["read", "activity"],
  create_task_comment: ["write", "comment"],
  list_task_comments: ["read", "comments"],
  update_task_comment: ["change", "aComment"],
  delete_task_comment: ["delete", "aComment"],
  create_time_entry: ["add", "timeTo"],
  update_time_entry: ["change", "time"],
  list_task_time_entries: ["read", "time"],
  list_notifications: ["read", "inbox"],
  list_conversations: ["read", "conversations"],
  mark_notifications_read: ["markRead", "inbox"],
  search: ["search", "in"],
  get_usage_report: ["read", "tokensOf"],
  jira_import: ["import", "data"],
  list_filters: ["read", "filters"],
  save_filter: ["change", "filter"],
  list_automations: ["read", "automations"],
  save_automation: ["change", "automation"],
  get_file: ["read", "file"],
  prepare_upload: ["add", "file"],
  list_trash: ["read", "trash"],
  restore_item: ["restore", "item", "thing"],
  watch: ["change", "watching", "thing"],
  short_link: ["create", "shortLink"],
  report_to_kura: ["write", "kuraReport"],
  decline_report: ["change", "kuraReport"],
  delete_item: ["delete", "item", "thing"],
  list_pages: ["read", "wiki"],
  get_page: ["read", "item", "page"],
  create_page: ["create", "item", "page"],
  update_page: ["change", "item", "page"],
  move_page: ["move", "item", "page"],
  link_page_to_task: ["add", "pageLink"],
  list_page_versions: ["read", "versions", "page"],
  list_page_comments: ["read", "comments", "page"],
  create_page_comment: ["write", "comment", "page"],
  save_page_template: ["change", "template"],
  get_project_standards: ["read", "standards"],
  list_sprints: ["read", "sprints"],
  create_sprint: ["create", "sprint"],
  update_sprint: ["change", "sprint"],
  start_sprint: ["start", "sprint"],
  close_sprint: ["close", "sprint"],
  get_sprint_report: ["read", "reports"],
  list_releases: ["read", "releases"],
  get_release: ["read", "release"],
  save_release: ["change", "release"],
  publish_release: ["publish", "release"],
  brain_read: ["read", "wiki"],
  brain_search: ["search", "in"],
  brain_change: ["change", "item", "page"],
  order_builds: ["create", "runs"],
  merge_pull_request: ["change", "item"],
  review_task: ["change", "item"],
  propose_agent: ["create", "item"],
  open_paths: ["change", "item"],
  answer_question: ["write", "answer"],
  decide_plan: ["change", "item"],
  team_status: ["read", "issues"],
  get_job_summary: ["read", "runs"],
  stop_agent_job: ["stop", "agent"],
  message_agent: ["write", "comment"],
};

/** Paths of the API that a key may call. Others are shown as they are. */
const paths: Record<string, Words> = {
  "GET /me": ["check", "connection"],
  "GET /me/timer": ["read", "timer"],
  "GET /me/notifications": ["read", "inbox"],
  "POST /me/notifications/read": ["change", "inbox"],
  "GET /workspaces": ["read", "workspaces"],
  "PATCH /workspaces/{id}": ["change", "settings"],
  "GET /workspaces/{id}/home": ["read", "home"],
  "GET /workspaces/{id}/activity": ["read", "activity"],
  "GET /workspaces/{id}/usage": ["read", "tokensOf"],
  "GET /workspaces/{id}/members": ["read", "people"],
  "GET /workspaces/{id}/people": ["read", "people"],
  "PATCH /workspaces/{id}/members/{user_id}": ["change", "people"],
  "DELETE /workspaces/{id}/members/{user_id}": ["change", "people"],
  "GET /workspaces/{id}/projects": ["read", "projects"],
  "POST /workspaces/{id}/projects": ["create", "place"],
  "GET /workspaces/{id}/issues": ["read", "issues"],
  "GET /workspaces/{id}/search": ["search", "in"],
  "GET /workspaces/{id}/trash": ["read", "trash"],
  "GET /workspaces/{id}/spaces": ["read", "wiki"],
  "GET /workspaces/{id}/labels": ["read", "labels"],
  "POST /workspaces/{id}/labels": ["create", "label"],
  "GET /workspaces/{id}/filters": ["read", "filters"],
  "POST /workspaces/{id}/filters": ["create", "filter"],
  "GET /workspaces/{id}/templates": ["read", "templates"],
  "POST /workspaces/{id}/templates": ["create", "template"],
  "GET /workspaces/{id}/standards": ["read", "standards"],
  "GET /workspaces/{id}/standards/incomplete": ["read", "standards"],
  "POST /workspaces/{id}/files": ["add", "file"],
  "POST /workspaces/{id}/import": ["import", "data"],
  "PATCH /labels/{id}": ["change", "label"],
  "DELETE /labels/{id}": ["delete", "label"],
  "PATCH /filters/{id}": ["change", "filter"],
  "DELETE /filters/{id}": ["delete", "filter"],
  "PATCH /templates/{id}": ["change", "template"],
  "DELETE /templates/{id}": ["delete", "template"],
  "GET /projects/{id}/automations": ["read", "automations"],
  "POST /projects/{id}/automations": ["create", "automation"],
  "POST /projects/{id}/automations/try": ["read", "automations"],
  "GET /projects/{id}/automations/{automation_id}": ["read", "automations"],
  "PATCH /projects/{id}/automations/{automation_id}": ["change", "automation"],
  "DELETE /projects/{id}/automations/{automation_id}": ["delete", "automation"],
  "GET /projects/{id}/automations/{automation_id}/runs": ["read", "automations"],
  "GET /projects/{id}": ["read", "settings"],
  "PATCH /projects/{id}": ["change", "settings"],
  "DELETE /projects/{id}": ["delete", "place"],
  "GET /projects/{id}/export": ["export", "place"],
  "GET /projects/{id}/standards": ["read", "standards"],
  "GET /projects/{id}/standards/incomplete": ["read", "standards"],
  "GET /projects/{id}/issue-links": ["read", "issues"],
  "GET /projects/{id}/velocity": ["read", "reports"],
  "GET /projects/{id}/flow": ["read", "reports"],
  "GET /projects/{id}/usage": ["read", "tokensOf"],
  "GET /projects/{id}/usage/pulls": ["read", "tokensOf"],
  "GET /projects/{id}/issue-templates": ["read", "issueTemplates"],
  "POST /issues/{issue}/template": ["create", "issueTemplate"],
  "PATCH /issue-templates/{id}": ["change", "issueTemplate"],
  "DELETE /issue-templates/{id}": ["delete", "issueTemplate"],
  "POST /projects/{id}/move": ["move", "place"],
  // Only people change how a project works, so these are refused.
  "PUT /projects/{id}/members/{user_id}": ["change", "people"],
  "DELETE /projects/{id}/members/{user_id}": ["change", "people"],
  "PUT /projects/{id}/transitions": ["change", "settings"],
  "PUT /projects/{id}/standards/{type_id}": ["change", "standards"],
  "DELETE /projects/{id}/standards/{type_id}": ["change", "standards"],
  "POST /projects/{id}/statuses": ["change", "settings"],
  "PATCH /statuses/{id}": ["change", "settings"],
  "DELETE /statuses/{id}": ["change", "settings"],
  "POST /projects/{id}/types": ["change", "settings"],
  "PATCH /types/{id}": ["change", "settings"],
  "DELETE /types/{id}": ["change", "settings"],
  "POST /projects/{id}/fields": ["change", "settings"],
  "PATCH /fields/{id}": ["change", "settings"],
  "DELETE /fields/{id}": ["change", "settings"],
  "POST /projects/{id}/issues": ["create", "item"],
  "GET /projects/{id}/issues/archive-done": ["read", "issues"],
  "POST /projects/{id}/issues/archive-done": ["archive", "doneIssues"],
  "POST /projects/{id}/issues/move-all": ["change", "someIssues"],
  "POST /projects/{id}/issues/plan": ["create", "someIssues"],
  "POST /issues/bulk": ["change", "someIssues"],
  "GET /issues/{issue}": ["read", "item"],
  "PATCH /issues/{issue}": ["change", "item"],
  "DELETE /issues/{issue}": ["delete", "item"],
  "POST /projects/{id}/claim": ["take", "item"],
  "POST /issues/{issue}/claim": ["take", "item"],
  "POST /issues/{issue}/agent/take-back": ["take", "itemBack"],
  "POST /issues/{issue}/agent/stop": ["stop", "agent"],
  "PATCH /issues/{issue}/run": ["change", "run"],
  "GET /issues/{issue}/runs": ["read", "runs"],
  "PUT /usage": ["report", "tokens"],
  "POST /issues/{issue}/questions": ["write", "question"],
  "POST /issues/{issue}/report/question": ["write", "question"],
  "POST /questions/{id}/answer": ["write", "answer"],
  "POST /issues/{issue}/agent-messages": ["write", "comment"],
  "POST /issues/{issue}/move": ["move", "item"],
  "POST /issues/{issue}/transfer": ["move", "item"],
  "POST /issues/{issue}/restore": ["restore", "item"],
  "POST /issues/{issue}/duplicate": ["copy", "item"],
  "GET /issues/{issue}/history": ["read", "history"],
  "GET /issues/{issue}/comments": ["read", "comments"],
  "POST /issues/{issue}/comments": ["write", "comment"],
  "POST /issues/{issue}/files": ["add", "fileTo"],
  "POST /issues/{issue}/links": ["change", "relations"],
  "DELETE /issue-links/{id}": ["change", "relations"],
  "GET /issues/{issue}/urls": ["read", "links"],
  "POST /issues/{issue}/urls": ["change", "links"],
  "PATCH /issue-urls/{id}": ["change", "links"],
  "DELETE /issue-urls/{id}": ["change", "links"],
  "GET /issues/{issue}/time": ["read", "time"],
  "POST /issues/{issue}/time": ["add", "timeTo"],
  "PATCH /time/{id}": ["change", "time"],
  "DELETE /time/{id}": ["change", "time"],
  "POST /time/{id}/stop": ["stop", "timer"],
  "PUT /issues/{issue}/watch": ["change", "watching"],
  "DELETE /issues/{issue}/watch": ["change", "watching"],
  "PATCH /comments/{id}": ["change", "aComment"],
  "DELETE /comments/{id}": ["delete", "aComment"],
  "GET /files/{id}": ["read", "file"],
  "DELETE /files/{id}": ["delete", "file"],
  "GET /projects/{id}/sprints": ["read", "sprints"],
  "POST /projects/{id}/sprints": ["create", "sprint"],
  "PATCH /sprints/{id}": ["change", "sprint"],
  "DELETE /sprints/{id}": ["delete", "sprint"],
  "GET /sprints/{id}/burndown": ["read", "reports"],
  "POST /sprints/{id}/start": ["start", "sprint"],
  "POST /sprints/{id}/close": ["close", "sprint"],
  "GET /projects/{id}/releases": ["read", "releases"],
  "POST /projects/{id}/releases": ["create", "release"],
  "POST /projects/{id}/releases/publish": ["publish", "release"],
  "GET /releases/{id}": ["read", "release"],
  "PATCH /releases/{id}": ["change", "release"],
  "DELETE /releases/{id}": ["delete", "release"],
  "POST /releases/{id}/issues": ["change", "release"],
  "POST /releases/{id}/release": ["publish", "release"],
  "POST /releases/{id}/tag": ["publish", "release"],
  "POST /releases/{id}/tag/stop": ["change", "release"],
  "POST /releases/{id}/tag/now": ["publish", "release"],
  "GET /releases/{id}/notes": ["read", "release"],
  "GET /spaces/{id}/pages": ["read", "wiki"],
  "POST /spaces/{id}/pages": ["create", "item", "page"],
  "GET /spaces/{id}/export": ["export", "wiki"],
  "POST /spaces/{id}/import": ["import", "data"],
  "GET /pages/{id}": ["read", "item", "page"],
  "PATCH /pages/{id}": ["change", "item", "page"],
  "DELETE /pages/{id}": ["delete", "item", "page"],
  "POST /pages/{id}/move": ["move", "item", "page"],
  "POST /pages/{id}/restore": ["restore", "item", "page"],
  "GET /pages/{id}/history": ["read", "history", "page"],
  "GET /pages/{id}/revisions": ["read", "versions", "page"],
  "GET /pages/{id}/revisions/{n}": ["read", "versions", "page"],
  "GET /pages/{id}/comments": ["read", "comments", "page"],
  "POST /pages/{id}/comments": ["write", "comment", "page"],
  "POST /pages/{id}/files": ["add", "fileTo", "page"],
  "POST /pages/{id}/issues/{issue}": ["add", "pageLink"],
  "DELETE /pages/{id}/issues/{issue}": ["remove", "pageLinkGone"],
  "PUT /pages/{id}/watch": ["change", "watching", "page"],
  "DELETE /pages/{id}/watch": ["change", "watching", "page"],
  "POST /short-links": ["create", "shortLink"],
};

export function wordsFor(action: string): Words | undefined {
  const known = action.includes(" ") ? paths : tools;
  return Object.hasOwn(known, action) ? known[action] : undefined;
}

/** The parts are put together from the tables above, so their texts are found by name. */
const say = t as (key: `keys.${string}`, names?: Record<string, string>) => string;

/** The forms of a name that languages with cases need. In English most are the same. */
const cases = { "": "acc", Of: "gen", To: "dat", In: "loc" } as const;

function forms(slot: "item" | "place", key: string, name?: string): Record<string, string> {
  return Object.fromEntries(
    Object.entries(cases).map(([suffix, form]) => [
      slot + suffix,
      name ? say(`keys.name.${key}.${form}`, { name }) : say(`keys.any.${key}.${form}`),
    ]),
  );
}

/** Long titles would push out what was done. */
const shortened = (title: string) =>
  title.length > 40 ? `${title.slice(0, 39).trimEnd()}…` : title;

export type Subject = Pick<ApiKeyCall, "issue_id" | "page_id" | "key" | "title">;

interface Did {
  action: string;
  /** Without it the call worked. */
  status?: string;
  about?: Subject | null;
  /** The project it happened in, when that is known. */
  project?: string;
  /** The name of the page stands beside it, so it is not said again. */
  short?: boolean;
}

/** "Changed the status of APP-12", or "Tried to delete APP-12" when that did not work. */
export function actionText({ action, status = "ok", about, project, short }: Did): string {
  if (action === "(unknown)") return t("keys.unknown");
  const words = wordsFor(action);
  if (!words) return t(action.includes(" ") ? "keys.called" : "keys.used", { name: action });

  const [verb, what, kind = "issue"] = words;
  const item = about?.key
    ? forms("item", "issue", about.key)
    : about?.page_id
      ? forms("item", "page", short ? undefined : shortened(about.title))
      : forms("item", about?.issue_id ? "issue" : kind);
  const place = forms("place", "project", project);
  const text = say(`keys.${status === "ok" ? "did" : "tried"}.${verb}`, {
    what: say(`keys.what.${what}`, { ...item, ...place }),
  });
  // Names keep their first letter.
  const name = about?.key || project;
  if (name && text.startsWith(name)) return text;
  return text.charAt(0).toLocaleUpperCase(getLocale()) + text.slice(1);
}

/** Why a call did not work, or null when it did. */
export function refusal(status: string): string | null {
  if (status === "ok") return null;
  const text = say(`keys.why.${status}`);
  return text.startsWith("keys.") ? t("keys.refused", { reason: status }) : text;
}

/** Nothing about a call is left out here but its time. */
const sameCall = (a: ApiKeyCall, b: ApiKeyCall) =>
  (["action", "status", "project_id", "issue_id", "page_id", "key", "ip", "client"] as const).every(
    (field) => a[field] === b[field],
  );

export interface CallGroup {
  /** The newest one. */
  call: ApiKeyCall;
  count: number;
  /** When the first one was. */
  since: number;
}

/** Equal calls that follow each other become one line. */
export function groupCalls(calls: ApiKeyCall[]): CallGroup[] {
  const groups: CallGroup[] = [];
  for (const call of calls) {
    const last = groups.at(-1);
    if (last && sameCall(last.call, call)) {
      last.count += 1;
      last.since = call.created_at;
    } else {
      groups.push({ call, count: 1, since: call.created_at });
    }
  }
  return groups;
}

const day = 86_400_000;
/** From here on people should think of a new key or a later end. */
const soon = 7 * day;

export type KeyState = "active" | "soon" | "expired" | "revoked";

export function keyState(key: ApiKey, now = Date.now()): KeyState {
  if (key.revoked_at !== null) return "revoked";
  if (key.expires_at === null) return "active";
  if (key.expires_at <= now) return "expired";
  return key.expires_at - now < soon ? "soon" : "active";
}
