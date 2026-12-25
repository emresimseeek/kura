import type { JobStep } from "@/api/types";
import { t as defaultT } from "@/i18n";
import { splitStepTitle } from "./logic";

export interface StepDisplayRow {
  /** Identity for selection, scrolling, and list keys (the call's seq or standalone step's seq). */
  seq: number;
  step: JobStep;
  /** Paired tool result or failed tool result when matched unambiguously. */
  result?: JobStep;
  /** True when the step is a standalone error or its paired result failed. */
  failed: boolean;
  /** Duration in milliseconds from the paired result or standalone step. */
  ms: number;
}

export interface PairedSteps {
  rows: StepDisplayRow[];
  /** Maps every raw step.seq (including paired result seqs) to its display row's seq. */
  seqToRowSeq: Map<number, number>;
}

/**
 * Pairs tool calls with their result (or failed tool result recorded as kind="error")
 * only when the match within the same attempt and exact title is unambiguous.
 * Overlapping calls with identical titles stay standalone so results are never swapped.
 */
export function pairSteps(steps: readonly JobStep[]): PairedSteps {
  const rows: StepDisplayRow[] = [];
  const seqToRowSeq = new Map<number, number>();
  const pending = new Map<string, { open: number[]; ambiguous: number }>();

  for (const step of steps) {
    const key = step.title ? `${step.attempt}\0${step.title}` : "";
    if (step.kind === "tool") {
      const idx = rows.length;
      rows.push({ seq: step.seq, step, failed: false, ms: step.ms });
      seqToRowSeq.set(step.seq, step.seq);
      if (key) {
        const bucket = pending.get(key) ?? { open: [], ambiguous: 0 };
        if (bucket.ambiguous > 0) {
          bucket.ambiguous++;
        } else {
          bucket.open.push(idx);
          if (bucket.open.length > 1) {
            bucket.ambiguous += bucket.open.length;
            bucket.open.length = 0;
          }
        }
        pending.set(key, bucket);
      }
      continue;
    }

    if (step.kind === "result" || step.kind === "error") {
      const bucket = key ? pending.get(key) : undefined;
      if (bucket && bucket.ambiguous === 0 && bucket.open.length === 1) {
        const callIdx = bucket.open.pop();
        const callRow = callIdx !== undefined ? rows[callIdx] : undefined;
        if (callRow) {
          callRow.result = step;
          callRow.ms = step.ms;
          callRow.failed = step.kind === "error";
          seqToRowSeq.set(step.seq, callRow.seq);
          pending.delete(key);
          continue;
        }
      }
      if (bucket && bucket.ambiguous > 0) {
        bucket.ambiguous--;
        if (bucket.ambiguous === 0 && bucket.open.length === 0) {
          pending.delete(key);
        }
      }
      rows.push({ seq: step.seq, step, failed: step.kind === "error", ms: step.ms });
      seqToRowSeq.set(step.seq, step.seq);
      continue;
    }

    rows.push({ seq: step.seq, step, failed: false, ms: step.ms });
    seqToRowSeq.set(step.seq, step.seq);
  }

  return { rows, seqToRowSeq };
}

type KuraToolKey =
  | "run.tool.get_task"
  | "run.tool.claim_task"
  | "run.tool.create_task"
  | "run.tool.update_task"
  | "run.tool.update_tasks"
  | "run.tool.update_task_status"
  | "run.tool.update_task_assignee"
  | "run.tool.move_task"
  | "run.tool.delete_task"
  | "run.tool.duplicate_task"
  | "run.tool.get_task_relations"
  | "run.tool.create_task_relation"
  | "run.tool.delete_task_relation"
  | "run.tool.attach_label_to_task"
  | "run.tool.detach_label_from_task"
  | "run.tool.add_task_link"
  | "run.tool.create_task_comment"
  | "run.tool.list_task_comments"
  | "run.tool.update_task_comment"
  | "run.tool.ask_question"
  | "run.tool.answer_question"
  | "run.tool.decide_plan"
  | "run.tool.review_task"
  | "run.tool.merge_pull_request"
  | "run.tool.search"
  | "run.tool.search_wiki"
  | "run.tool.list_pages"
  | "run.tool.get_page"
  | "run.tool.create_page"
  | "run.tool.update_page"
  | "run.tool.create_page_comment"
  | "run.tool.link_page_to_task"
  | "run.tool.brain_read"
  | "run.tool.brain_search"
  | "run.tool.brain_change"
  | "run.tool.get_project"
  | "run.tool.list_projects"
  | "run.tool.get_project_standards"
  | "run.tool.list_sprints"
  | "run.tool.list_releases"
  | "run.tool.order_builds"
  | "run.tool.run_build"
  | "run.tool.build_wait"
  | "run.tool.build_output"
  | "run.tool.build_queue"
  | "run.tool.whoami"
  | "run.tool.propose_agent"
  | "run.tool.team_status"
  | "run.tool.message_agent"
  | "run.tool.stop_agent_job";

const kuraToolMap: Readonly<Record<string, KuraToolKey>> = {
  get_task: "run.tool.get_task",
  claim_task: "run.tool.claim_task",
  create_task: "run.tool.create_task",
  update_task: "run.tool.update_task",
  update_tasks: "run.tool.update_tasks",
  update_task_status: "run.tool.update_task_status",
  update_task_assignee: "run.tool.update_task_assignee",
  move_task: "run.tool.move_task",
  delete_task: "run.tool.delete_task",
  duplicate_task: "run.tool.duplicate_task",
  get_task_relations: "run.tool.get_task_relations",
  create_task_relation: "run.tool.create_task_relation",
  delete_task_relation: "run.tool.delete_task_relation",
  attach_label_to_task: "run.tool.attach_label_to_task",
  detach_label_from_task: "run.tool.detach_label_from_task",
  add_task_link: "run.tool.add_task_link",
  create_task_comment: "run.tool.create_task_comment",
  list_task_comments: "run.tool.list_task_comments",
  update_task_comment: "run.tool.update_task_comment",
  ask_question: "run.tool.ask_question",
  answer_question: "run.tool.answer_question",
  decide_plan: "run.tool.decide_plan",
  review_task: "run.tool.review_task",
  merge_pull_request: "run.tool.merge_pull_request",
  search: "run.tool.search",
  list_pages: "run.tool.list_pages",
  get_page: "run.tool.get_page",
  create_page: "run.tool.create_page",
  update_page: "run.tool.update_page",
  create_page_comment: "run.tool.create_page_comment",
  link_page_to_task: "run.tool.link_page_to_task",
  brain_read: "run.tool.brain_read",
  brain_search: "run.tool.brain_search",
  brain_change: "run.tool.brain_change",
  get_project: "run.tool.get_project",
  list_projects: "run.tool.list_projects",
  get_project_standards: "run.tool.get_project_standards",
  list_sprints: "run.tool.list_sprints",
  list_releases: "run.tool.list_releases",
  order_builds: "run.tool.order_builds",
  run_build: "run.tool.run_build",
  build_wait: "run.tool.build_wait",
  build_output: "run.tool.build_output",
  build_queue: "run.tool.build_queue",
  whoami: "run.tool.whoami",
  propose_agent: "run.tool.propose_agent",
  team_status: "run.tool.team_status",
  message_agent: "run.tool.message_agent",
  stop_agent_job: "run.tool.stop_agent_job",
};

const priorityInputKeys = [
  "task_id",
  "task",
  "issue",
  "issue_id",
  "key",
  "page_id",
  "page",
  "query",
  "q",
  "file_path",
  "path",
  "paths",
  "command",
  "pattern",
  "title",
  "name",
  "url",
  "release",
  "sprint",
  "project",
  "project_id",
  "space_id",
  "workspace",
  "comment_id",
  "target_task_id",
  "body",
  "text",
  "label",
  "status",
  "assignee",
] as const;

/** Parses JSON object/array strings; returns undefined for plain text or truncated JSON. */
export function parseJsonValue(raw: string): unknown {
  const trimmed = raw.trim();
  if (!trimmed || (trimmed[0] !== "{" && trimmed[0] !== "[")) return undefined;
  try {
    return JSON.parse(trimmed) as unknown;
  } catch {
    return undefined;
  }
}

function firstLine(value: string): string {
  const trimmed = value.trim();
  const idx = trimmed.search(/[\r\n]/);
  return idx === -1 ? trimmed : trimmed.slice(0, idx).trim();
}

function scalarToText(value: unknown): string {
  if (typeof value === "string") return firstLine(value);
  if (typeof value === "number" || typeof value === "boolean") return String(value);
  if (Array.isArray(value)) {
    const items = value
      .slice(0, 3)
      .map((item) =>
        typeof item === "string" || typeof item === "number" ? firstLine(String(item)) : "",
      )
      .filter(Boolean);
    if (items.length === 0) return "";
    return value.length > 3 ? `${items.join(", ")}, …` : items.join(", ");
  }
  return "";
}

/** Extracts a priority string value even when a JSON body was truncated mid-stream. */
export function extractFirstJsonValue(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed.startsWith("{")) return "";
  for (const key of priorityInputKeys) {
    const re = new RegExp(`"${key}"\\s*:\\s*"((?:\\\\.|[^"\\\\])*)"`);
    const match = re.exec(trimmed);
    if (match?.[1]) {
      try {
        const decoded = JSON.parse(`"${match[1]}"`) as string;
        const line = firstLine(decoded);
        if (line) return line;
      } catch {
        const line = firstLine(match[1]);
        if (line) return line;
      }
    }
  }
  const fallback = /"[^"]+"\s*:\s*"((?:\\.|[^"\\])+)"/.exec(trimmed);
  if (fallback?.[1]) {
    try {
      return firstLine(JSON.parse(`"${fallback[1]}"`) as string);
    } catch {
      return firstLine(fallback[1]);
    }
  }
  return "";
}

function pickUsefulInputValue(parsed: unknown, rawBody: string, titleTarget: string): string {
  if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
    const rec = parsed as Record<string, unknown>;
    for (const key of priorityInputKeys) {
      if (!(key in rec)) continue;
      const text = scalarToText(rec[key]);
      if (text) return text;
    }
    for (const value of Object.values(rec)) {
      const text = scalarToText(value);
      if (text) return text;
    }
  } else if (Array.isArray(parsed)) {
    const text = scalarToText(parsed);
    if (text) return text;
  }
  const partial = extractFirstJsonValue(rawBody);
  if (partial) return partial;
  return titleTarget.trim();
}

/** Tools of Kura itself and those that the runner gives to an agent. */
function isOwnServer(server: string): boolean {
  return server === "kura" || server === "runner";
}

function parseToolTitle(rawTitle: string): {
  server: string;
  name: string;
  titleTarget: string;
  isKura: boolean;
} {
  const trimmed = rawTitle.trim();
  let head = trimmed;
  let titleTarget = "";

  const colonSpace = trimmed.indexOf(": ");
  if (colonSpace > 0) {
    const left = trimmed.slice(0, colonSpace).trim();
    const right = trimmed.slice(colonSpace + 2).trim();
    // Codex emits MCP tools as "server: tool_name".
    if (/^[a-z0-9-]+$/.test(left) && /^[a-zA-Z0-9_-]+$/.test(right)) {
      return { server: left, name: right, titleTarget: "", isKura: isOwnServer(left) };
    }
    head = left;
    titleTarget = right;
  } else if (/^[a-z0-9-]+:[a-zA-Z0-9_-]+$/.test(trimmed)) {
    // ACP adapters emit MCP tools as "server:tool_name".
    const idx = trimmed.indexOf(":");
    const server = trimmed.slice(0, idx);
    const name = trimmed.slice(idx + 1);
    return { server, name, titleTarget: "", isKura: isOwnServer(server) };
  }

  const mcpMatch = /^mcp__([^_]+(?:_[^_]+)*?)__(.+)$/.exec(head);
  if (mcpMatch?.[1] && mcpMatch[2]) {
    return {
      server: mcpMatch[1],
      name: mcpMatch[2],
      titleTarget,
      isKura: isOwnServer(mcpMatch[1]),
    };
  }

  if (head.startsWith("kura_")) {
    const rest = head.slice("kura_".length);
    if (rest in kuraToolMap) {
      return { server: "kura", name: rest, titleTarget, isKura: true };
    }
  }

  return { server: "", name: head, titleTarget, isKura: head in kuraToolMap };
}

export type ToolKind = "search" | "edit" | "run" | "other";

/** What a tool does, from the first word of its name. What it works on does not count. */
export function toolKind(title: string): ToolKind {
  const word = parseToolTitle(title).name.split(" ", 1)[0]?.toLowerCase() ?? "";
  if (/search|grep|glob|find/.test(word)) return "search";
  if (/edit|write|patch|create|update|change/.test(word)) return "edit";
  if (/^(bash|shell|command|run|build)/.test(word)) return "run";
  return "other";
}

export interface FormattedToolCall {
  verb: string;
  target: string;
  label: string;
}

type TranslateFn = typeof defaultT;

/** Formats a tool call (or old tool step without input) into one calm readable line. */
export function formatToolCall(
  title: string,
  body: string,
  translate: TranslateFn = defaultT,
): FormattedToolCall {
  const info = parseToolTitle(title);
  const parsed = parseJsonValue(body);
  const target = pickUsefulInputValue(parsed, body, info.titleTarget);

  if (info.isKura && info.name in kuraToolMap) {
    let key = kuraToolMap[info.name];
    if (
      info.name === "search" &&
      parsed &&
      typeof parsed === "object" &&
      !Array.isArray(parsed) &&
      (parsed as Record<string, unknown>).kind === "page"
    ) {
      key = "run.tool.search_wiki";
    }
    if (key) {
      let verb = translate(`agents.${key}`);
      if (!target && verb.endsWith(":")) verb = verb.slice(0, -1);
      return {
        verb,
        target,
        label: target ? `${verb} ${target}` : verb,
      };
    }
  }

  if (!info.server && !body && !info.titleTarget) {
    const split = splitStepTitle(title);
    return { verb: split.verb, target: split.target, label: title.trim() };
  }

  const verb = info.name || title.trim();
  return {
    verb,
    target,
    label: target ? `${verb} ${target}` : verb,
  };
}

/** Formats a running tool step in the present progressive form for live talk lines. */
export function formatToolCallActive(
  title: string,
  body: string,
  translate: TranslateFn = defaultT,
): string {
  const info = parseToolTitle(title);
  const parsed = parseJsonValue(body);
  const target = pickUsefulInputValue(parsed, body, info.titleTarget);

  if (info.isKura && info.name in kuraToolActiveMap) {
    let key = kuraToolActiveMap[info.name];
    if (
      info.name === "search" &&
      parsed &&
      typeof parsed === "object" &&
      !Array.isArray(parsed) &&
      (parsed as Record<string, unknown>).kind === "page"
    ) {
      key = "run.toolActive.search_wiki";
    }
    if (key) {
      let verb = translate(`agents.${key}`);
      if (!target && verb.endsWith(":")) verb = verb.slice(0, -1);
      return target ? `${verb} ${target}` : verb;
    }
  }

  const lower = info.name.toLowerCase();
  if (lower === "toolsearch") return translate("agents.run.toolActive.builtin_prep");
  if (lower === "read") {
    const verb = translate("agents.run.toolActive.builtin_read");
    return target ? `${verb} ${target}` : verb;
  }
  if (lower === "edit" || lower === "write" || lower === "edit files") {
    const verb = translate("agents.run.toolActive.builtin_edit");
    return target ? `${verb} ${target}` : verb;
  }
  if (lower === "bash" || lower === "command") {
    const verb = translate("agents.run.toolActive.builtin_run");
    return target ? `${verb} ${target}` : verb;
  }
  if (lower === "grep" || lower === "glob" || lower === "web search" || lower === "websearch") {
    const verb = translate("agents.run.toolActive.builtin_search");
    return target ? `${verb} ${target}` : verb;
  }

  const fallback = formatToolCall(title, body, translate);
  return fallback.label;
}

type KuraToolActiveKey =
  | "run.toolActive.get_task"
  | "run.toolActive.claim_task"
  | "run.toolActive.create_task"
  | "run.toolActive.update_task"
  | "run.toolActive.update_tasks"
  | "run.toolActive.update_task_status"
  | "run.toolActive.update_task_assignee"
  | "run.toolActive.move_task"
  | "run.toolActive.delete_task"
  | "run.toolActive.duplicate_task"
  | "run.toolActive.get_task_relations"
  | "run.toolActive.create_task_relation"
  | "run.toolActive.delete_task_relation"
  | "run.toolActive.attach_label_to_task"
  | "run.toolActive.detach_label_from_task"
  | "run.toolActive.add_task_link"
  | "run.toolActive.create_task_comment"
  | "run.toolActive.list_task_comments"
  | "run.toolActive.update_task_comment"
  | "run.toolActive.ask_question"
  | "run.toolActive.answer_question"
  | "run.toolActive.decide_plan"
  | "run.toolActive.review_task"
  | "run.toolActive.merge_pull_request"
  | "run.toolActive.search"
  | "run.toolActive.search_wiki"
  | "run.toolActive.list_pages"
  | "run.toolActive.get_page"
  | "run.toolActive.create_page"
  | "run.toolActive.update_page"
  | "run.toolActive.create_page_comment"
  | "run.toolActive.link_page_to_task"
  | "run.toolActive.brain_read"
  | "run.toolActive.brain_search"
  | "run.toolActive.brain_change"
  | "run.toolActive.get_project"
  | "run.toolActive.list_projects"
  | "run.toolActive.get_project_standards"
  | "run.toolActive.list_sprints"
  | "run.toolActive.list_releases"
  | "run.toolActive.order_builds"
  | "run.toolActive.run_build"
  | "run.toolActive.build_wait"
  | "run.toolActive.build_output"
  | "run.toolActive.build_queue"
  | "run.toolActive.whoami"
  | "run.toolActive.propose_agent"
  | "run.toolActive.team_status"
  | "run.toolActive.message_agent"
  | "run.toolActive.stop_agent_job";

const kuraToolActiveMap: Readonly<Record<string, KuraToolActiveKey>> = {
  get_task: "run.toolActive.get_task",
  claim_task: "run.toolActive.claim_task",
  create_task: "run.toolActive.create_task",
  update_task: "run.toolActive.update_task",
  update_tasks: "run.toolActive.update_tasks",
  update_task_status: "run.toolActive.update_task_status",
  update_task_assignee: "run.toolActive.update_task_assignee",
  move_task: "run.toolActive.move_task",
  delete_task: "run.toolActive.delete_task",
  duplicate_task: "run.toolActive.duplicate_task",
  get_task_relations: "run.toolActive.get_task_relations",
  create_task_relation: "run.toolActive.create_task_relation",
  delete_task_relation: "run.toolActive.delete_task_relation",
  attach_label_to_task: "run.toolActive.attach_label_to_task",
  detach_label_from_task: "run.toolActive.detach_label_from_task",
  add_task_link: "run.toolActive.add_task_link",
  create_task_comment: "run.toolActive.create_task_comment",
  list_task_comments: "run.toolActive.list_task_comments",
  update_task_comment: "run.toolActive.update_task_comment",
  ask_question: "run.toolActive.ask_question",
  answer_question: "run.toolActive.answer_question",
  decide_plan: "run.toolActive.decide_plan",
  review_task: "run.toolActive.review_task",
  merge_pull_request: "run.toolActive.merge_pull_request",
  search: "run.toolActive.search",
  list_pages: "run.toolActive.list_pages",
  get_page: "run.toolActive.get_page",
  create_page: "run.toolActive.create_page",
  update_page: "run.toolActive.update_page",
  create_page_comment: "run.toolActive.create_page_comment",
  link_page_to_task: "run.toolActive.link_page_to_task",
  brain_read: "run.toolActive.brain_read",
  brain_search: "run.toolActive.brain_search",
  brain_change: "run.toolActive.brain_change",
  get_project: "run.toolActive.get_project",
  list_projects: "run.toolActive.list_projects",
  get_project_standards: "run.toolActive.get_project_standards",
  list_sprints: "run.toolActive.list_sprints",
  list_releases: "run.toolActive.list_releases",
  order_builds: "run.toolActive.order_builds",
  run_build: "run.toolActive.run_build",
  build_wait: "run.toolActive.build_wait",
  build_output: "run.toolActive.build_output",
  build_queue: "run.toolActive.build_queue",
  whoami: "run.toolActive.whoami",
  propose_agent: "run.toolActive.propose_agent",
  team_status: "run.toolActive.team_status",
  message_agent: "run.toolActive.message_agent",
  stop_agent_job: "run.toolActive.stop_agent_job",
};

const prepToolNames = new Set([
  "ToolSearch",
  "whoami",
  "list_projects",
  "list_workspaces",
  "list_workspace_members",
  "list_workspace_labels",
  "get_project_standards",
  "build_queue",
]);

export type DisplayEntry =
  | { kind: "row"; seq: number; row: StepDisplayRow }
  | { kind: "prep"; seq: number; rows: StepDisplayRow[]; ms: number };

/** Returns true when a tool row only prepares context and did not fail. */
export function isPrepToolRow(row: StepDisplayRow): boolean {
  if (row.step.kind !== "tool" || row.failed) return false;
  const info = parseToolTitle(row.step.title);
  if (info.server && info.server !== "kura" && info.server !== "runner") return false;
  return prepToolNames.has(info.name);
}

/** Folds runs of 2 or more consecutive preparation tool rows into one quiet entry. */
export function foldPrepRows(rows: readonly StepDisplayRow[]): DisplayEntry[] {
  const out: DisplayEntry[] = [];
  let i = 0;
  while (i < rows.length) {
    const current = rows[i];
    if (!current) break;
    if (!isPrepToolRow(current)) {
      out.push({ kind: "row", seq: current.seq, row: current });
      i++;
      continue;
    }
    let j = i + 1;
    while (j < rows.length) {
      const next = rows[j];
      if (!next || !isPrepToolRow(next)) break;
      j++;
    }
    const group = rows.slice(i, j);
    if (group.length >= 2) {
      const ms = group.reduce((sum, item) => sum + item.ms, 0);
      out.push({ kind: "prep", seq: current.seq, rows: group, ms });
    } else {
      out.push({ kind: "row", seq: current.seq, row: current });
    }
    i = j;
  }
  return out;
}

export function formatEffortLabel(effort: string, translate: TranslateFn = defaultT): string {
  switch (effort) {
    case "low":
      return translate("agents.settings.effort.low");
    case "medium":
      return translate("agents.settings.effort.medium");
    case "high":
      return translate("agents.settings.effort.high");
    case "xhigh":
      return translate("agents.settings.effort.xhigh");
    default:
      return effort;
  }
}
