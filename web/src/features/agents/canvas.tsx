import { Maximize2, Minus, Plus, RotateCcw, Trash2 } from "lucide-react";
import {
  type KeyboardEvent,
  type PointerEvent,
  useEffect,
  useMemo,
  useRef,
  useState,
  type WheelEvent,
} from "react";
import {
  useMessageJob,
  usePostTalkMessage,
  useStopJob,
  useTalkMessages,
  useUpdateTeamNode,
} from "@/api/runners";
import type { AgentJob, AgentProposal, TeamNode } from "@/api/types";
import { Markdown } from "@/components/editor";
import { IconButton } from "@/components/icon-button";
import { RowMenu } from "@/components/row-menu";
import { Button } from "@/components/ui/button";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { AgentComposer } from "./composer";
import { canReparent, canvasNodeHeight, canvasNodeWidth, computeMove, layoutTree } from "./logic";
import { ProposalCard } from "./proposal-card";
import { type AgentLiveStatus, ProgramTile, StatusDot } from "./status";
import { isTalkJobOpen, TalkLiveLine } from "./talk-live-line";
import { useStickToEnd } from "./use-stick-to-end";

interface TeamCanvasProps {
  workspaceId: string;
  projectId: string;
  nodes: readonly TeamNode[];
  statuses: ReadonlyMap<string, AgentLiveStatus>;
  talkJobs: ReadonlyMap<string, AgentJob | null>;
  selectedNode: TeamNode | null;
  onSelectNode: (node: TeamNode) => void;
  onExpandTalk: () => void;
  onOpenRun: (jobId: string) => void;
  renderAddBelow?: (node: TeamNode) => React.ReactNode;
  canManage: boolean;
  canWrite: boolean;
  readOnly?: boolean;
  onRemoveNode?: (node: TeamNode) => void;
  proposals: readonly AgentProposal[];
}

const minZoom = 0.4;
const maxZoom = 2;
const clampZoom = (z: number) => Math.max(minZoom, Math.min(maxZoom, z));

/** Dotted team tree canvas with zoom, pan, drag-to-reparent and floating talk card. */
export function TeamCanvas({
  workspaceId,
  projectId,
  nodes,
  statuses,
  talkJobs,
  selectedNode,
  onSelectNode,
  onExpandTalk,
  onOpenRun,
  renderAddBelow,
  canManage,
  canWrite,
  readOnly = false,
  onRemoveNode,
  proposals,
}: TeamCanvasProps) {
  const containerRef = useRef<HTMLDivElement>(null);
  const updateNode = useUpdateTeamNode(projectId);

  const activeAgentIds = useMemo(() => {
    const ids = new Set<string>();
    for (const [agentId, status] of statuses) {
      if (status.tone === "running") ids.add(agentId);
    }
    return ids;
  }, [statuses]);

  const layout = useMemo(() => layoutTree(nodes, activeAgentIds), [nodes, activeAgentIds]);

  const [zoom, setZoom] = useState(1);
  const [pan, setPan] = useState({ x: 0, y: 0 });
  const centeredRef = useRef(false);

  // Center tree vertically above the floating talk card on first layout.
  useEffect(() => {
    if (centeredRef.current || layout.nodes.length === 0) return;
    const el = containerRef.current;
    if (!el) return;
    centeredRef.current = true;
    const w = el.clientWidth;
    const h = el.clientHeight - 280;
    const fitZoom = clampZoom(
      Math.min(
        1,
        (w - 48) / Math.max(1, layout.width),
        Math.max(0.62, h / Math.max(1, layout.height)),
      ),
    );
    setZoom(fitZoom);
    setPan({
      x: (w - layout.width * fitZoom) / 2,
      y: Math.max(16, (Math.max(h, 240) - layout.height * fitZoom) / 2),
    });
  }, [layout.width, layout.height, layout.nodes.length]);

  // The tree keeps its place in the middle when the sidebar or the window changes the width.
  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    let width = el.clientWidth;
    const observer = new ResizeObserver(() => {
      const diff = el.clientWidth - width;
      width = el.clientWidth;
      if (diff !== 0) setPan((old) => ({ ...old, x: old.x + diff / 2 }));
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  const resetView = () => {
    const el = containerRef.current;
    if (!el || layout.nodes.length === 0) {
      setZoom(1);
      setPan({ x: 0, y: 0 });
      return;
    }
    const w = el.clientWidth;
    const h = el.clientHeight - 280;
    const fitZoom = clampZoom(Math.min(1, (w - 48) / Math.max(1, layout.width)));
    setZoom(fitZoom);
    setPan({
      x: (w - layout.width * fitZoom) / 2,
      y: Math.max(20, (Math.max(h, 240) - layout.height * fitZoom) / 2),
    });
  };

  // Multi-touch pinch + pan tracking.
  const pointersRef = useRef(new Map<number, { x: number; y: number }>());
  const panStartRef = useRef<{ x: number; y: number; px: number; py: number } | null>(null);
  const pinchStartRef = useRef<{ dist: number; zoom: number } | null>(null);

  // Node drag-to-reparent state.
  const [dragState, setDragState] = useState<{
    nodeId: string;
    startX: number;
    startY: number;
    dx: number;
    dy: number;
    active: boolean;
    hoverParentId: string | null;
  } | null>(null);

  const handleCanvasPointerDown = (event: PointerEvent<HTMLDivElement>) => {
    if ((event.target as HTMLElement).closest("[data-canvas-node],[data-canvas-ui]")) return;
    event.currentTarget.setPointerCapture(event.pointerId);
    pointersRef.current.set(event.pointerId, { x: event.clientX, y: event.clientY });
    if (pointersRef.current.size === 1) {
      panStartRef.current = { x: event.clientX, y: event.clientY, px: pan.x, py: pan.y };
      pinchStartRef.current = null;
    } else if (pointersRef.current.size === 2) {
      const [a, b] = [...pointersRef.current.values()];
      if (a && b) {
        pinchStartRef.current = { dist: Math.hypot(a.x - b.x, a.y - b.y), zoom };
      }
      panStartRef.current = null;
    }
  };

  const handleCanvasPointerMove = (event: PointerEvent<HTMLDivElement>) => {
    if (pointersRef.current.has(event.pointerId)) {
      pointersRef.current.set(event.pointerId, { x: event.clientX, y: event.clientY });
    }
    if (pointersRef.current.size === 2 && pinchStartRef.current) {
      const [a, b] = [...pointersRef.current.values()];
      if (a && b) {
        const dist = Math.hypot(a.x - b.x, a.y - b.y);
        if (pinchStartRef.current.dist > 0) {
          setZoom(clampZoom((pinchStartRef.current.zoom * dist) / pinchStartRef.current.dist));
        }
      }
      return;
    }
    if (panStartRef.current && pointersRef.current.size === 1) {
      setPan({
        x: panStartRef.current.px + (event.clientX - panStartRef.current.x),
        y: panStartRef.current.py + (event.clientY - panStartRef.current.y),
      });
    }
  };

  const handleCanvasPointerUp = (event: PointerEvent<HTMLDivElement>) => {
    pointersRef.current.delete(event.pointerId);
    if (pointersRef.current.size < 2) pinchStartRef.current = null;
    if (pointersRef.current.size === 0) panStartRef.current = null;
  };

  const handleWheel = (event: WheelEvent<HTMLDivElement>) => {
    if ((event.target as HTMLElement).closest("[data-canvas-ui]")) return;
    if (event.ctrlKey || event.metaKey) {
      event.preventDefault();
      const factor = event.deltaY < 0 ? 1.08 : 0.92;
      setZoom((z) => clampZoom(z * factor));
    } else {
      setPan((p) => ({ x: p.x - event.deltaX, y: p.y - event.deltaY }));
    }
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if ((event.target as HTMLElement).closest("input,textarea,button")) return;
    const step = 48;
    if (event.key === "ArrowLeft") {
      event.preventDefault();
      setPan((p) => ({ ...p, x: p.x + step }));
    } else if (event.key === "ArrowRight") {
      event.preventDefault();
      setPan((p) => ({ ...p, x: p.x - step }));
    } else if (event.key === "ArrowUp") {
      event.preventDefault();
      setPan((p) => ({ ...p, y: p.y + step }));
    } else if (event.key === "ArrowDown") {
      event.preventDefault();
      setPan((p) => ({ ...p, y: p.y - step }));
    } else if (event.key === "+" || event.key === "=") {
      event.preventDefault();
      setZoom((z) => clampZoom(z * 1.15));
    } else if (event.key === "-") {
      event.preventDefault();
      setZoom((z) => clampZoom(z / 1.15));
    } else if (event.key === "0") {
      event.preventDefault();
      resetView();
    }
  };

  const findDropTarget = (nodeId: string, clientX: number, clientY: number): string | null => {
    const rect = containerRef.current?.getBoundingClientRect();
    if (!rect) return null;
    const worldX = (clientX - rect.left - pan.x) / zoom;
    const worldY = (clientY - rect.top - pan.y) / zoom;
    for (const item of layout.nodes) {
      if (item.node.id === nodeId) continue;
      if (
        worldX >= item.x &&
        worldX <= item.x + canvasNodeWidth &&
        worldY >= item.y &&
        worldY <= item.y + canvasNodeHeight
      ) {
        return canReparent(nodes, nodeId, item.node.id) ? item.node.id : null;
      }
    }
    return null;
  };

  const handleNodePointerDown = (event: PointerEvent<HTMLButtonElement>, node: TeamNode) => {
    if (!canManage || readOnly) return;
    event.stopPropagation();
    event.currentTarget.setPointerCapture(event.pointerId);
    setDragState({
      nodeId: node.id,
      startX: event.clientX,
      startY: event.clientY,
      dx: 0,
      dy: 0,
      active: false,
      hoverParentId: null,
    });
  };

  const handleNodePointerMove = (event: PointerEvent<HTMLButtonElement>, node: TeamNode) => {
    if (!dragState || dragState.nodeId !== node.id) return;
    const dx = event.clientX - dragState.startX;
    const dy = event.clientY - dragState.startY;
    const active = dragState.active || Math.hypot(dx, dy) > 6;
    const hoverParentId = active ? findDropTarget(node.id, event.clientX, event.clientY) : null;
    setDragState({ ...dragState, dx, dy, active, hoverParentId });
  };

  const handleNodePointerUp = (event: PointerEvent<HTMLButtonElement>, node: TeamNode) => {
    if (!dragState || dragState.nodeId !== node.id) return;
    event.stopPropagation();
    const current = dragState;
    setDragState(null);
    if (!current.active) {
      onSelectNode(node);
      return;
    }
    if (current.hoverParentId) {
      const move = computeMove(nodes, node.id, current.hoverParentId);
      if (move) {
        updateNode.mutate({ nodeId: node.id, patch: move });
      }
    }
  };

  return (
    <div
      ref={containerRef}
      role="application"
      // biome-ignore lint/a11y/noNoninteractiveTabindex: canvas accepts keyboard pan and zoom
      tabIndex={0}
      aria-label={t("agents.team.canvasLabel")}
      onPointerDown={handleCanvasPointerDown}
      onPointerMove={handleCanvasPointerMove}
      onPointerUp={handleCanvasPointerUp}
      onPointerCancel={handleCanvasPointerUp}
      onWheel={handleWheel}
      onKeyDown={handleKeyDown}
      className="relative min-h-0 flex-1 touch-none select-none overflow-hidden outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
      style={{
        backgroundImage:
          "radial-gradient(circle, color-mix(in oklab, var(--foreground) 9%, transparent) 1px, transparent 1.2px)",
        backgroundSize: "24px 24px",
        backgroundPosition: `${pan.x % 24}px ${pan.y % 24}px`,
      }}
    >
      <div
        className="absolute top-0 left-0 origin-top-left"
        style={{
          width: layout.width,
          height: layout.height,
          transform: `translate(${pan.x}px, ${pan.y}px) scale(${zoom})`,
        }}
      >
        <svg
          aria-hidden="true"
          className="pointer-events-none absolute inset-0 h-full w-full"
          fill="none"
        >
          {layout.edges.map((edge) => (
            <path
              key={`${edge.fromId}-${edge.toId}`}
              d={edge.d}
              stroke={
                edge.active
                  ? "var(--tag-green)"
                  : "color-mix(in oklab, var(--foreground) 22%, transparent)"
              }
              strokeWidth={edge.active ? 2 : 1.5}
              strokeDasharray={edge.active ? "3 7" : undefined}
              strokeLinecap={edge.active ? "round" : undefined}
            />
          ))}
        </svg>

        {layout.nodes.map(({ node, x, y }) => {
          const status = statuses.get(node.agent_id) ?? {
            tone: "idle" as const,
            line: t("agents.state.free"),
            job: null,
            issue: null,
          };
          const isSelected = selectedNode?.id === node.id;
          const isDragging = dragState?.nodeId === node.id && dragState.active;
          const isDropTarget = dragState?.hoverParentId === node.id;
          const offsetX = isDragging ? dragState.dx / zoom : 0;
          const offsetY = isDragging ? dragState.dy / zoom : 0;

          return (
            <div key={node.id}>
              <button
                type="button"
                data-canvas-node={node.id}
                onPointerDown={(e) => handleNodePointerDown(e, node)}
                onPointerMove={(e) => handleNodePointerMove(e, node)}
                onPointerUp={(e) => handleNodePointerUp(e, node)}
                onPointerCancel={() => setDragState(null)}
                onClick={() => {
                  if (!canManage || readOnly) onSelectNode(node);
                }}
                onDoubleClick={() => {
                  onSelectNode(node);
                  onExpandTalk();
                }}
                style={{
                  left: x + offsetX,
                  top: y + offsetY,
                  width: canvasNodeWidth,
                  height: canvasNodeHeight,
                }}
                className={cn(
                  "absolute flex items-center gap-3 rounded-[20px] border px-[15px] text-left transition-shadow",
                  "bg-[color-mix(in_oklab,var(--muted)_35%,var(--background))] shadow-[0_6px_20px_rgb(0_0_0/0.10)] dark:shadow-[0_6px_20px_rgb(0_0_0/0.35)]",
                  isSelected && "border-[color-mix(in_oklab,var(--foreground)_55%,transparent)]",
                  isDropTarget && "border-dashed border-foreground ring-2 ring-foreground/20",
                  isDragging &&
                    "z-20 cursor-grabbing opacity-90 shadow-[0_14px_30px_rgb(0_0_0/0.24)]",
                )}
              >
                <ProgramTile program={status.job?.program || node.effective_program} size={40} />
                <div className="min-w-0 flex-1">
                  <div className="truncate font-semibold text-[15px] leading-5">{node.role}</div>
                  <div className="mt-0.5 flex items-center gap-2 text-muted-foreground text-[13px] leading-[18px]">
                    <StatusDot tone={status.tone} />
                    <span className="truncate">{status.line}</span>
                  </div>
                </div>
              </button>
              {isSelected && canManage && !readOnly && renderAddBelow && (
                <div
                  data-canvas-ui=""
                  style={{
                    left: x + offsetX + canvasNodeWidth / 2 - 14,
                    top: y + offsetY + canvasNodeHeight + 14,
                  }}
                  className="absolute z-10"
                >
                  {renderAddBelow(node)}
                </div>
              )}
            </div>
          );
        })}
      </div>

      {/* Subtle zoom controls in bottom right */}
      <div
        data-canvas-ui=""
        className="absolute right-4 bottom-4 flex items-center gap-0.5 rounded-lg border bg-background/95 p-0.5 shadow-sm max-md:hidden"
      >
        <IconButton
          label={t("agents.team.zoomOut")}
          onClick={() => setZoom((z) => clampZoom(z / 1.15))}
        >
          <Minus aria-hidden="true" />
        </IconButton>
        <Button
          type="button"
          variant="ghost"
          size="sm"
          className="h-7 px-2 font-normal text-muted-foreground text-xs tabular-nums"
          aria-label={t("agents.team.zoomReset")}
          onClick={resetView}
        >
          {Math.round(zoom * 100)}%
        </Button>
        <IconButton
          label={t("agents.team.zoomIn")}
          onClick={() => setZoom((z) => clampZoom(z * 1.15))}
        >
          <Plus aria-hidden="true" />
        </IconButton>
        <IconButton label={t("agents.team.zoomReset")} onClick={resetView}>
          <RotateCcw aria-hidden="true" />
        </IconButton>
      </div>

      {/* Floating talk card (own team) or calm read-only run bar (other team) */}
      {selectedNode &&
        (readOnly ? (
          <div
            data-canvas-ui=""
            className={cn(
              "absolute bottom-6 left-1/2 flex w-[min(420px,calc(100%-2rem))] -translate-x-1/2 items-center gap-3 rounded-[16px] border px-3.5 py-2.5",
              "bg-[color-mix(in_oklab,var(--muted)_35%,var(--background))] shadow-[0_12px_36px_rgb(0_0_0/0.16)] backdrop-blur-sm dark:shadow-[0_12px_36px_rgb(0_0_0/0.45)]",
            )}
          >
            <ProgramTile
              program={
                statuses.get(selectedNode.agent_id)?.job?.program || selectedNode.effective_program
              }
              size={32}
            />
            <div className="min-w-0 flex-1">
              <div className="truncate font-semibold text-sm leading-5">{selectedNode.role}</div>
              <div className="flex items-center gap-1.5 text-muted-foreground text-xs leading-4">
                <StatusDot tone={statuses.get(selectedNode.agent_id)?.tone ?? "idle"} />
                <span className="truncate">
                  {statuses.get(selectedNode.agent_id)?.line ?? t("agents.state.free")}
                </span>
              </div>
            </div>
            <Button variant="outline" size="sm" className="shrink-0" onClick={onExpandTalk}>
              {t("agents.team.openRuns")}
            </Button>
            {onRemoveNode && (
              <RowMenu
                label={t("common.actionsFor", { name: selectedNode.role })}
                className="shrink-0"
              >
                <DropdownMenuItem variant="destructive" onSelect={() => onRemoveNode(selectedNode)}>
                  <Trash2 aria-hidden="true" />
                  {t("agents.team.removeFromProject")}
                </DropdownMenuItem>
              </RowMenu>
            )}
          </div>
        ) : (
          <FloatingTalkCard
            workspaceId={workspaceId}
            projectId={projectId}
            node={selectedNode}
            talkJob={talkJobs.get(selectedNode.agent_id) ?? null}
            canWrite={canWrite}
            canManage={canManage}
            proposal={selectedNode.parent_id === null ? proposals[0] : undefined}
            onExpand={onExpandTalk}
            onOpenRun={onOpenRun}
          />
        ))}
    </div>
  );
}

function FloatingTalkCard({
  workspaceId,
  projectId,
  node,
  talkJob,
  canWrite,
  canManage,
  proposal,
  onExpand,
  onOpenRun,
}: {
  workspaceId: string;
  projectId: string;
  node: TeamNode;
  talkJob: AgentJob | null;
  canWrite: boolean;
  canManage: boolean;
  proposal?: AgentProposal;
  onExpand: () => void;
  onOpenRun: (jobId: string) => void;
}) {
  const [text, setText] = useState("");
  const messagesQuery = useTalkMessages(projectId, node.agent_id);
  const send = usePostTalkMessage(projectId, node.agent_id);
  const sendToJob = useMessageJob();
  const stop = useStopJob();
  const latest = useMemo(() => {
    const pages = messagesQuery.data?.pages ?? [];
    const flat = pages.flat();
    // API returns newest first; show fewer messages when an open proposal card is shown.
    return flat.slice(0, proposal ? 1 : 2).reverse();
  }, [messagesQuery.data, proposal]);

  const activeJob = isTalkJobOpen(talkJob) ? talkJob : null;
  const sending = send.isPending || sendToJob.isPending;
  const shown = latest.length > 0 || Boolean(proposal) || Boolean(activeJob) || sending;
  const scrollRef = useRef<HTMLDivElement>(null);
  const contentRef = useRef<HTMLDivElement>(null);
  useStickToEnd(scrollRef, contentRef, node.id, shown);

  const handleSend = async () => {
    const body = text.trim();
    if (!body) return;
    if (activeJob) {
      await sendToJob.mutateAsync({ id: activeJob.id, body });
    } else {
      await send.mutateAsync(body);
    }
    setText("");
  };

  return (
    <div
      data-canvas-ui=""
      className={cn(
        "absolute bottom-6 left-1/2 w-[min(680px,calc(100%-2rem))] -translate-x-1/2 rounded-[20px] border p-2",
        "bg-[color-mix(in_oklab,var(--muted)_35%,var(--background))] shadow-[0_18px_50px_rgb(0_0_0/0.22)] backdrop-blur-sm dark:shadow-[0_18px_50px_rgb(0_0_0/0.5)]",
      )}
    >
      <div className="flex items-center gap-2.5 px-3 pt-2 pb-1 pr-1.5">
        <ProgramTile program={activeJob?.program || node.effective_program} size={24} />
        <span className="min-w-0 flex-1 truncate font-semibold text-sm">{node.role}</span>
        <IconButton
          label={t("agents.talk.expand")}
          onClick={onExpand}
          className="text-muted-foreground hover:text-foreground"
        >
          <Maximize2 aria-hidden="true" />
        </IconButton>
      </div>

      {shown && (
        <div ref={scrollRef} className="max-h-72 overflow-y-auto px-3 pt-2 pb-3">
          <div ref={contentRef} className="flex flex-col gap-3 text-sm leading-5">
            {latest.map((message) =>
              message.author_id ? (
                <div
                  key={message.id}
                  className="min-w-0 max-w-[85%] self-end rounded-[14px] bg-muted px-3.5 py-2"
                >
                  <Markdown value={message.body} workspaceId={workspaceId} />
                </div>
              ) : (
                <div key={message.id} className="min-w-0 max-w-full">
                  <Markdown value={message.body} workspaceId={workspaceId} />
                </div>
              ),
            )}
            <TalkLiveLine
              workspaceId={workspaceId}
              job={activeJob}
              sending={sending}
              onStop={activeJob ? () => stop.mutate(activeJob.id) : undefined}
              stopping={stop.isPending}
              onOpenRun={onOpenRun}
            />
            {proposal && (
              <ProposalCard projectId={projectId} proposal={proposal} canManage={canManage} />
            )}
          </div>
        </div>
      )}

      <AgentComposer
        workspaceId={workspaceId}
        compact
        placeholder={t(
          activeJob ? "agents.composer.placeholderWorking" : "agents.composer.placeholder",
          { name: node.role },
        )}
        value={text}
        onChange={setText}
        onSend={handleSend}
        pending={sending}
        disabled={!canWrite}
        error={send.error ?? sendToJob.error}
      />
    </div>
  );
}
