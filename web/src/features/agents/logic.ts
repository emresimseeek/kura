import type { AgentJob, JobStep, ProjectRole, TeamNode } from "@/api/types";

export interface TreeItem {
  node: TeamNode;
  depth: number;
  children: TreeItem[];
}

export interface FlatTreeItem {
  node: TeamNode;
  depth: number;
}

export interface LayoutNode {
  node: TeamNode;
  depth: number;
  x: number;
  y: number;
}

export interface LayoutEdge {
  fromId: string;
  toId: string;
  d: string;
  active: boolean;
}

export interface TreeLayout {
  nodes: LayoutNode[];
  edges: LayoutEdge[];
  width: number;
  height: number;
}

export const canvasNodeWidth = 248;
export const canvasNodeHeight = 76;
export const canvasColGap = 16;
export const canvasRowGap = 80;
export const canvasPadding = 16;

function byPosition(a: TeamNode, b: TeamNode): number {
  return a.position - b.position || a.created_at - b.created_at || a.id.localeCompare(b.id);
}

/** Builds an ordered forest from flat team nodes. Orphan nodes whose parent is missing become roots. */
export function buildTree(nodes: readonly TeamNode[]): TreeItem[] {
  const known = new Set(nodes.map((node) => node.id));
  const childrenMap = new Map<string | null, TeamNode[]>();
  for (const node of nodes) {
    const key = node.parent_id && known.has(node.parent_id) ? node.parent_id : null;
    const list = childrenMap.get(key) ?? [];
    list.push(node);
    childrenMap.set(key, list);
  }
  const visited = new Set<string>();
  const walk = (parentId: string | null, depth: number): TreeItem[] => {
    const list = (childrenMap.get(parentId) ?? []).slice().sort(byPosition);
    const items: TreeItem[] = [];
    for (const node of list) {
      if (visited.has(node.id)) continue;
      visited.add(node.id);
      items.push({
        node,
        depth,
        children: walk(node.id, depth + 1),
      });
    }
    return items;
  };
  return walk(null, 0);
}

/** Flattens the team tree in pre-order DFS for indented lists. */
export function flattenTree(nodes: readonly TeamNode[]): FlatTreeItem[] {
  const out: FlatTreeItem[] = [];
  const visit = (items: readonly TreeItem[]) => {
    for (const item of items) {
      out.push({ node: item.node, depth: item.depth });
      visit(item.children);
    }
  };
  visit(buildTree(nodes));
  return out;
}

/** Returns all descendant node IDs of nodeId. */
export function descendantIds(nodes: readonly TeamNode[], nodeId: string): Set<string> {
  const childrenMap = new Map<string, string[]>();
  for (const node of nodes) {
    if (!node.parent_id) continue;
    const list = childrenMap.get(node.parent_id) ?? [];
    list.push(node.id);
    childrenMap.set(node.parent_id, list);
  }
  const out = new Set<string>();
  const stack = [...(childrenMap.get(nodeId) ?? [])];
  while (stack.length > 0) {
    const current = stack.pop();
    if (!current || out.has(current)) continue;
    out.add(current);
    for (const child of childrenMap.get(current) ?? []) stack.push(child);
  }
  return out;
}

/**
 * Checks whether nodeId may move under newParentId.
 * Rejects self-parenting, cycles, missing parents, and creating a second root.
 */
export function canReparent(
  nodes: readonly TeamNode[],
  nodeId: string,
  newParentId: string | null,
): boolean {
  const target = nodes.find((node) => node.id === nodeId);
  if (!target) return false;
  if (newParentId === nodeId) return false;
  if (newParentId === null) {
    const otherRoot = nodes.find((node) => node.parent_id === null && node.id !== nodeId);
    return !otherRoot;
  }
  if (!nodes.some((node) => node.id === newParentId)) return false;
  return !descendantIds(nodes, nodeId).has(newParentId);
}

/** Computes a validated PATCH payload for moving a node under newParentId. */
export function computeMove(
  nodes: readonly TeamNode[],
  nodeId: string,
  newParentId: string | null,
  position?: number,
): { parent_id: string | null; position: number } | null {
  if (!canReparent(nodes, nodeId, newParentId)) return null;
  const current = nodes.find((node) => node.id === nodeId);
  if (!current) return null;
  const siblings = nodes
    .filter((node) => node.id !== nodeId && node.parent_id === newParentId)
    .sort(byPosition);
  const nextPos =
    position === undefined ? siblings.length : Math.max(0, Math.min(position, siblings.length));
  if (current.parent_id === newParentId && current.position === nextPos) return null;
  return { parent_id: newParentId, position: nextPos };
}

/** Smooth orthogonal connector matching the approved canvas drawing. */
function connectorPath(fromX: number, fromY: number, toX: number, toY: number): string {
  const x1 = fromX + canvasNodeWidth / 2;
  const y1 = fromY + canvasNodeHeight;
  const x2 = toX + canvasNodeWidth / 2;
  const y2 = toY;
  if (Math.abs(x1 - x2) < 1) {
    return `M${x1} ${y1}V${y2}`;
  }
  const midY = y1 + (y2 - y1) * 0.45;
  const r = Math.min(16, Math.abs(x2 - x1) / 2, Math.abs(midY - y1), Math.abs(y2 - midY));
  const dir = x2 > x1 ? 1 : -1;
  return [
    `M${x1} ${y1}`,
    `V${midY - r}`,
    `Q${x1} ${midY} ${x1 + dir * r} ${midY}`,
    `H${x2 - dir * r}`,
    `Q${x2} ${midY} ${x2} ${midY + r}`,
    `V${y2}`,
  ].join("");
}

/** Computes a balanced top-down layout and connector paths for the team canvas. */
export function layoutTree(
  nodes: readonly TeamNode[],
  activeAgentIds: ReadonlySet<string> = new Set(),
): TreeLayout {
  const roots = buildTree(nodes);
  if (roots.length === 0) {
    return { nodes: [], edges: [], width: 0, height: 0 };
  }

  const widths = new Map<string, number>();
  const measure = (item: TreeItem): number => {
    if (item.children.length === 0) {
      widths.set(item.node.id, canvasNodeWidth);
      return canvasNodeWidth;
    }
    const total =
      item.children.reduce((sum, child) => sum + measure(child), 0) +
      canvasColGap * (item.children.length - 1);
    const width = Math.max(canvasNodeWidth, total);
    widths.set(item.node.id, width);
    return width;
  };
  for (const root of roots) measure(root);

  const placed: LayoutNode[] = [];
  const positions = new Map<string, LayoutNode>();
  let maxX = 0;
  let maxY = 0;

  const place = (item: TreeItem, left: number, depth: number) => {
    const span = widths.get(item.node.id) ?? canvasNodeWidth;
    const x = left + (span - canvasNodeWidth) / 2;
    const y = canvasPadding + depth * (canvasNodeHeight + canvasRowGap);
    const entry: LayoutNode = { node: item.node, depth, x, y };
    placed.push(entry);
    positions.set(item.node.id, entry);
    maxX = Math.max(maxX, x + canvasNodeWidth);
    maxY = Math.max(maxY, y + canvasNodeHeight);

    if (item.children.length === 0) return;
    const childrenSpan =
      item.children.reduce(
        (sum, child) => sum + (widths.get(child.node.id) ?? canvasNodeWidth),
        0,
      ) +
      canvasColGap * (item.children.length - 1);
    let cursor = left + (span - childrenSpan) / 2;
    for (const child of item.children) {
      const childSpan = widths.get(child.node.id) ?? canvasNodeWidth;
      place(child, cursor, depth + 1);
      cursor += childSpan + canvasColGap;
    }
  };

  let cursorX = canvasPadding;
  for (const root of roots) {
    const span = widths.get(root.node.id) ?? canvasNodeWidth;
    place(root, cursorX, 0);
    cursorX += span + canvasColGap * 1.5;
  }

  const edges: LayoutEdge[] = [];
  const visitEdges = (item: TreeItem) => {
    const from = positions.get(item.node.id);
    if (!from) return;
    for (const child of item.children) {
      const to = positions.get(child.node.id);
      if (to) {
        edges.push({
          fromId: item.node.id,
          toId: child.node.id,
          d: connectorPath(from.x, from.y, to.x, to.y),
          active: activeAgentIds.has(child.node.agent_id),
        });
      }
      visitEdges(child);
    }
  };
  for (const root of roots) visitEdges(root);

  return {
    nodes: placed,
    edges,
    width: maxX + canvasPadding,
    height: maxY + canvasPadding,
  };
}

/** Highest step sequence number currently loaded, or -1 when empty. */
export function maxStepSeq(steps: readonly JobStep[]): number {
  let max = -1;
  for (const step of steps) {
    if (step.seq > max) max = step.seq;
  }
  return max;
}

/**
 * Merges incoming live steps into an existing list without duplicates, sorted by seq and attempt.
 * Returns the original array reference when nothing changed.
 */
export function mergeSteps(existing: readonly JobStep[], incoming: readonly JobStep[]): JobStep[] {
  if (incoming.length === 0) return existing as JobStep[];
  const bySeq = new Map<number, JobStep>();
  for (const step of existing) bySeq.set(step.seq, step);
  let changed = false;
  for (const step of incoming) {
    const prev = bySeq.get(step.seq);
    if (
      !prev ||
      prev.attempt !== step.attempt ||
      prev.body !== step.body ||
      prev.title !== step.title ||
      prev.kind !== step.kind ||
      prev.ms !== step.ms
    ) {
      bySeq.set(step.seq, step);
      changed = true;
    }
  }
  if (!changed) return existing as JobStep[];
  return [...bySeq.values()].sort((a, b) => a.seq - b.seq || a.attempt - b.attempt);
}

export type TimelineTone = "text" | "tool" | "error" | "active";

export interface TimelineSegment {
  seq: number;
  seqs: number[];
  tone: TimelineTone;
  weight: number;
  title: string;
}

/** Builds proportional timeline segments for the bar above a run. */
export function buildTimelineSegments(
  steps: readonly JobStep[],
  job: Pick<AgentJob, "state" | "started_at" | "ended_at">,
  now: number,
): TimelineSegment[] {
  if (steps.length === 0) return [];
  const segments: TimelineSegment[] = [];
  for (let i = 0; i < steps.length; i++) {
    const step = steps[i];
    if (!step) continue;
    const next = steps[i + 1];
    const fallbackEnd =
      next?.at ??
      (job.state === "running" ? now : (job.ended_at ?? step.at + Math.max(step.ms, 1000)));
    const span = step.ms > 0 ? step.ms : Math.max(1000, fallbackEnd - step.at);
    const isLastLive = i === steps.length - 1 && job.state === "running";
    const tone: TimelineTone =
      step.kind === "error"
        ? "error"
        : isLastLive
          ? "active"
          : step.kind === "tool"
            ? "tool"
            : "text";
    // Keep very short steps visible next to multi-minute ones.
    const weight = Math.max(1, Math.min(20, Math.round(span / 3000) || 1));
    segments.push({
      seq: step.seq,
      seqs: [step.seq],
      tone,
      weight,
      title: step.title || step.kind,
    });
  }
  // Cap visual segments for very long runs while keeping all errors and active end visible.
  if (segments.length <= 48) return segments;
  const stepSize = segments.length / 48;
  const compacted: TimelineSegment[] = [];
  for (let b = 0; b < 48; b++) {
    const start = Math.floor(b * stepSize);
    const end = Math.max(start + 1, Math.floor((b + 1) * stepSize));
    const slice = segments.slice(start, end);
    const last = slice[slice.length - 1];
    if (!last) continue;
    const hasActive = slice.some((s) => s.tone === "active");
    const hasError = slice.some((s) => s.tone === "error");
    const hasTool = slice.some((s) => s.tone === "tool");
    const weight = slice.reduce((sum, s) => sum + s.weight, 0);
    compacted.push({
      seq: last.seq,
      seqs: slice.flatMap((s) => s.seqs),
      tone: hasActive ? "active" : hasError ? "error" : hasTool ? "tool" : "text",
      weight,
      title: last.title,
    });
  }
  return compacted;
}

/** Extracts "+add -del" summary from a step title or body when present. */
export function parseDiffStat(text: string): { added: number; removed: number } | null {
  const match = /\+(\d+)\s+[-−](\d+)/.exec(text);
  if (!match) return null;
  const added = Number(match[1]);
  const removed = Number(match[2]);
  if (!Number.isFinite(added) || !Number.isFinite(removed)) return null;
  return { added, removed };
}

export interface AgentFieldPermissions {
  isOwner: boolean;
  canManage: boolean;
  canEditPlace: boolean;
  canEditOverrides: boolean;
  canReadOverrides: boolean;
  canEditSetup: boolean;
  canReadSetup: boolean;
  canRemove: boolean;
  canPause: boolean;
  canReadCommonBrain: boolean;
  canReadProjectBrain: boolean;
  canEditBrain: boolean;
}

/** Resolves who can view and edit every field of a team agent. */
export function agentFieldPermissions({
  accountId,
  ownerId,
  projectAccess,
  projectArchived,
}: {
  accountId: string;
  ownerId: string | null | undefined;
  projectAccess: ProjectRole | "read" | "write" | "manage";
  projectArchived: boolean;
}): AgentFieldPermissions {
  const isOwner = Boolean(ownerId && ownerId === accountId);
  const canManage = projectAccess === "manage";
  const writable = !projectArchived;
  return {
    isOwner,
    canManage,
    canEditPlace: isOwner && projectAccess !== "read" && writable,
    canEditOverrides: isOwner && writable,
    canReadOverrides: isOwner,
    canEditSetup: isOwner && writable,
    canReadSetup: isOwner,
    canRemove: (isOwner || canManage) && writable,
    canPause: isOwner,
    canReadCommonBrain: isOwner,
    canReadProjectBrain: isOwner || canManage,
    canEditBrain: isOwner && writable,
  };
}

/** Formats step elapsed offset as "m:ss" (or "h:mm:ss" above an hour). */
export function formatOffset(ms: number): string {
  const totalSeconds = Math.max(0, Math.floor(ms / 1000));
  const hours = Math.floor(totalSeconds / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const seconds = totalSeconds % 60;
  const pad = (n: number) => String(n).padStart(2, "0");
  if (hours > 0) return `${hours}:${pad(minutes)}:${pad(seconds)}`;
  return `${minutes}:${pad(seconds)}`;
}

/** Formats a step duration compactly ("1 s", "22 s", "1:12"). */
export function formatStepDuration(ms: number): string {
  if (ms <= 0) return "";
  if (ms < 1000) return "<1 s";
  const seconds = Math.round(ms / 1000);
  if (seconds < 60) return `${seconds} s`;
  return formatOffset(seconds * 1000);
}

/** Formats byte count as KB with one decimal for brain meters ("1.8"). */
export function formatKB(bytes: number): string {
  return (bytes / 1024).toFixed(bytes % 1024 === 0 ? 0 : 1);
}

/** Splits a step title into verb + rest for quiet visual hierarchy ("Read orders-page.tsx"). */
export function splitStepTitle(title: string): { verb: string; target: string } {
  const trimmed = title.trim();
  const space = trimmed.indexOf(" ");
  if (space === -1) return { verb: trimmed, target: "" };
  return { verb: trimmed.slice(0, space), target: trimmed.slice(space + 1) };
}
