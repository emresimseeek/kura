import { Minus, Plus, RotateCcw } from "lucide-react";
import {
  type KeyboardEvent,
  type PointerEvent,
  useEffect,
  useMemo,
  useRef,
  useState,
  type WheelEvent,
} from "react";
import { useUpdateTeamNode } from "@/api/runners";
import type { AgentProposal, TeamNode } from "@/api/types";
import { IconButton } from "@/components/icon-button";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { canReparent, canvasNodeHeight, canvasNodeWidth, computeMove, layoutTree } from "./logic";
import { ProposalCard } from "./proposal-card";
import { type AgentLiveStatus, ProgramTile, StatusDot } from "./status";

interface TeamCanvasProps {
  projectId: string;
  nodes: readonly TeamNode[];
  standaloneNodes?: readonly TeamNode[];
  statuses: ReadonlyMap<string, AgentLiveStatus>;
  unreadAgentIds?: ReadonlySet<string>;
  selectedNode: TeamNode | null;
  onSelectNode: (node: TeamNode) => void;
  renderAddBelow?: (node: TeamNode) => React.ReactNode;
  canManage: boolean;
  readOnly?: boolean;
  proposals: readonly AgentProposal[];
}

const minZoom = 0.4;
const maxZoom = 2;
const clampZoom = (z: number) => Math.max(minZoom, Math.min(maxZoom, z));

/** Dotted team tree canvas with zoom, pan, drag-to-reparent and bottom-left zoom control. */
export function TeamCanvas({
  projectId,
  nodes,
  standaloneNodes = [],
  statuses,
  unreadAgentIds,
  selectedNode,
  onSelectNode,
  renderAddBelow,
  canManage,
  readOnly = false,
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
  const hasMovedRef = useRef(false);

  const centerLayout = (width: number, height: number) => {
    const fitZoom = clampZoom(
      Math.min(
        1,
        width / Math.max(1, layout.width),
        Math.max(0.62, height / Math.max(1, layout.height)),
      ),
    );
    setZoom(fitZoom);
    setPan({
      x: (width - layout.width * fitZoom) / 2,
      y: Math.max(16, (height - layout.height * fitZoom) / 2),
    });
  };

  // Keep the tree centered automatically until the user manually pans or zooms.
  // biome-ignore lint/correctness/useExhaustiveDependencies: centerLayout only uses layout dimensions
  useEffect(() => {
    if (hasMovedRef.current || layout.nodes.length === 0) return;
    const el = containerRef.current;
    if (!el || el.clientWidth <= 0 || el.clientHeight <= 0) return;
    centerLayout(el.clientWidth, el.clientHeight);
  }, [layout.width, layout.height, layout.nodes.length]);

  // Keep the tree centered or preserve relative offset when the left area changes size.
  // biome-ignore lint/correctness/useExhaustiveDependencies: centerLayout only uses layout dimensions
  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    let width = el.clientWidth;
    let height = el.clientHeight;
    const observer = new ResizeObserver(() => {
      const nextWidth = el.clientWidth;
      const nextHeight = el.clientHeight;
      if (nextWidth <= 0 || nextHeight <= 0) return;
      if (!hasMovedRef.current && layout.nodes.length > 0) {
        centerLayout(nextWidth, nextHeight);
      } else {
        const dx = nextWidth - width;
        const dy = nextHeight - height;
        if (dx !== 0 || dy !== 0) {
          setPan((old) => ({ x: old.x + dx / 2, y: old.y + dy / 2 }));
        }
      }
      width = nextWidth;
      height = nextHeight;
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, [layout.width, layout.height, layout.nodes.length]);

  const resetView = () => {
    hasMovedRef.current = false;
    const el = containerRef.current;
    if (!el || layout.nodes.length === 0) {
      setZoom(1);
      setPan({ x: 0, y: 0 });
      return;
    }
    centerLayout(el.clientWidth, el.clientHeight);
  };

  // Multi-touch pinch + pan tracking.
  const pointersRef = useRef(new Map<number, { x: number; y: number }>());
  const panStartRef = useRef<{ x: number; y: number; px: number; py: number } | null>(null);
  const pinchStartRef = useRef<{ dist: number; zoom: number } | null>(null);

  // Node drag-to-reparent state.
  const draggedRef = useRef(false);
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
          hasMovedRef.current = true;
          setZoom(clampZoom((pinchStartRef.current.zoom * dist) / pinchStartRef.current.dist));
        }
      }
      return;
    }
    if (panStartRef.current && pointersRef.current.size === 1) {
      const dx = event.clientX - panStartRef.current.x;
      const dy = event.clientY - panStartRef.current.y;
      if (dx !== 0 || dy !== 0) hasMovedRef.current = true;
      setPan({
        x: panStartRef.current.px + dx,
        y: panStartRef.current.py + dy,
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
    hasMovedRef.current = true;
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
      hasMovedRef.current = true;
      setPan((p) => ({ ...p, x: p.x + step }));
    } else if (event.key === "ArrowRight") {
      event.preventDefault();
      hasMovedRef.current = true;
      setPan((p) => ({ ...p, x: p.x - step }));
    } else if (event.key === "ArrowUp") {
      event.preventDefault();
      hasMovedRef.current = true;
      setPan((p) => ({ ...p, y: p.y + step }));
    } else if (event.key === "ArrowDown") {
      event.preventDefault();
      hasMovedRef.current = true;
      setPan((p) => ({ ...p, y: p.y - step }));
    } else if (event.key === "+" || event.key === "=") {
      event.preventDefault();
      hasMovedRef.current = true;
      setZoom((z) => clampZoom(z * 1.15));
    } else if (event.key === "-") {
      event.preventDefault();
      hasMovedRef.current = true;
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
    draggedRef.current = false;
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
    if (current.active) {
      draggedRef.current = true;
      if (current.hoverParentId) {
        const move = computeMove(nodes, node.id, current.hoverParentId);
        if (move) {
          updateNode.mutate({ nodeId: node.id, patch: move });
        }
      }
      return;
    }
    draggedRef.current = false;
  };

  return (
    <div className="flex min-h-0 flex-1 flex-col">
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
                  aria-current={isSelected ? "true" : undefined}
                  onPointerDown={(e) => handleNodePointerDown(e, node)}
                  onPointerMove={(e) => handleNodePointerMove(e, node)}
                  onPointerUp={(e) => handleNodePointerUp(e, node)}
                  onPointerCancel={() => setDragState(null)}
                  onClick={() => {
                    if (draggedRef.current) {
                      draggedRef.current = false;
                      return;
                    }
                    onSelectNode(node);
                  }}
                  style={{
                    left: x + offsetX,
                    top: y + offsetY,
                    width: canvasNodeWidth,
                    height: canvasNodeHeight,
                  }}
                  className={cn(
                    "absolute flex items-center gap-3 rounded-[16px] border px-3.5 text-left transition-shadow",
                    "bg-[color-mix(in_oklab,var(--muted)_35%,var(--background))]",
                    isSelected && "border-[color-mix(in_oklab,var(--foreground)_55%,transparent)]",
                    isDropTarget && "border-dashed border-foreground ring-2 ring-foreground/20",
                    isDragging &&
                      "z-20 cursor-grabbing opacity-90 shadow-[0_14px_30px_rgb(0_0_0/0.24)]",
                  )}
                >
                  <ProgramTile program={status.job?.program || node.effective_program} size={36} />
                  <div className="min-w-0 flex-1">
                    <div className="truncate font-semibold text-sm leading-5">{node.role}</div>
                    <div className="mt-0.5 flex items-center gap-1.5 text-muted-foreground text-[12px] leading-[17px]">
                      <StatusDot tone={status.tone} />
                      <span className="truncate tabular-nums" title={status.line}>
                        {status.headline ?? status.line}
                      </span>
                    </div>
                    {status.meta && (
                      <div className="truncate pl-[13px] text-muted-foreground text-[11px] leading-[15px] tabular-nums">
                        {status.meta}
                      </div>
                    )}
                  </div>
                  {unreadAgentIds?.has(node.agent_id) && (
                    <>
                      <span
                        data-talk-unread=""
                        aria-hidden="true"
                        className="size-2 shrink-0 rounded-full bg-primary"
                      />
                      <span className="sr-only"> {t("agents.talk.unread")}</span>
                    </>
                  )}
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

        {/* Zoom controls in the bottom-left corner matching A.png */}
        <div
          data-canvas-ui=""
          className="absolute bottom-(--gutter) left-(--gutter) flex items-center gap-0.5 rounded-[9px] border bg-background/95 p-0.5 shadow-sm"
        >
          <IconButton
            label={t("agents.team.zoomOut")}
            onClick={() => {
              hasMovedRef.current = true;
              setZoom((z) => clampZoom(z / 1.15));
            }}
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
            onClick={() => {
              hasMovedRef.current = true;
              setZoom((z) => clampZoom(z * 1.15));
            }}
          >
            <Plus aria-hidden="true" />
          </IconButton>
          <IconButton label={t("agents.team.zoomReset")} onClick={resetView}>
            <RotateCcw aria-hidden="true" />
          </IconButton>
        </div>
      </div>

      {standaloneNodes.length > 0 && (
        <div className="flex shrink-0 flex-wrap gap-2 border-t bg-background px-(--gutter) py-2.5">
          {standaloneNodes.map((node) => {
            const isSelected = selectedNode?.id === node.id;
            const unread = Boolean(unreadAgentIds?.has(node.agent_id));
            return (
              <button
                key={node.id}
                type="button"
                aria-current={isSelected ? "true" : undefined}
                onClick={() => onSelectNode(node)}
                className={cn(
                  "flex items-center gap-2 rounded-lg border px-2.5 py-1.5 text-sm transition-colors",
                  isSelected ? "bg-muted font-medium" : "hover:bg-muted/50",
                )}
              >
                <ProgramTile program={node.effective_program} size={24} />
                <span className="truncate">{node.role}</span>
                {unread && (
                  <>
                    <span
                      data-talk-unread=""
                      aria-hidden="true"
                      className="size-2 shrink-0 rounded-full bg-primary"
                    />
                    <span className="sr-only"> {t("agents.talk.unread")}</span>
                  </>
                )}
              </button>
            );
          })}
        </div>
      )}

      {proposals.length > 0 && (
        <div className="max-h-56 shrink-0 overflow-y-auto border-t bg-background px-(--gutter) py-3">
          <div className="grid gap-2">
            {proposals.map((proposal) => (
              <ProposalCard
                key={proposal.id}
                projectId={projectId}
                proposal={proposal}
                canManage={canManage}
              />
            ))}
          </div>
        </div>
      )}
    </div>
  );
}
