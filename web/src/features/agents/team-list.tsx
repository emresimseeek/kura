import { GitFork, Plus } from "lucide-react";
import type { TeamNode } from "@/api/types";
import { IconButton } from "@/components/icon-button";
import { ScrollArea } from "@/components/layout";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { flattenTree } from "./logic";
import { type AgentLiveStatus, ProgramTile, StatusDot } from "./status";

interface TeamListProps {
  nodes: readonly TeamNode[];
  statuses: ReadonlyMap<string, AgentLiveStatus>;
  selectedId: string | null;
  onSelect: (node: TeamNode) => void;
  canManage: boolean;
  addControl?: React.ReactNode;
  onAdd?: () => void;
  onShowCanvas?: () => void;
  className?: string;
}

/** Indented team tree sidebar matching B-dark.png / B-light.png and phone list. */
export function TeamList({
  nodes,
  statuses,
  selectedId,
  onSelect,
  canManage,
  addControl,
  onAdd,
  onShowCanvas,
  className,
}: TeamListProps) {
  const flat = flattenTree(nodes);

  return (
    <aside className={cn("flex min-h-0 flex-col border-r", className)}>
      <div className="flex h-[52px] shrink-0 items-center gap-1 pr-3.5 pl-6 max-md:h-14 max-md:pl-4">
        <h2 className="min-w-0 flex-1 truncate font-semibold text-sm">{t("agents.title")}</h2>
        {onShowCanvas && (
          <IconButton
            label={t("agents.talk.showCanvas")}
            onClick={onShowCanvas}
            className="text-muted-foreground hover:text-foreground max-md:hidden"
          >
            <GitFork aria-hidden="true" />
          </IconButton>
        )}
        {canManage &&
          (addControl ??
            (onAdd ? (
              <IconButton
                label={t("agents.addAgent")}
                onClick={onAdd}
                className="text-muted-foreground hover:text-foreground"
              >
                <Plus aria-hidden="true" />
              </IconButton>
            ) : null))}
      </div>
      <ScrollArea>
        <ul className="grid min-w-0 grid-cols-1 gap-0.5 px-2.5 pt-1.5 pb-4 max-md:px-2">
          {flat.map(({ node, depth }) => {
            const status = statuses.get(node.agent_id) ?? {
              tone: "idle" as const,
              line: t("agents.state.free"),
              job: null,
              issue: null,
            };
            const selected = node.id === selectedId;
            return (
              <li key={node.id} className="min-w-0">
                <button
                  type="button"
                  onClick={() => onSelect(node)}
                  aria-current={selected ? "true" : undefined}
                  style={{ paddingLeft: `${10 + Math.min(depth, 4) * 20}px` }}
                  className={cn(
                    "flex h-14 w-full min-w-0 items-center gap-2.5 overflow-hidden rounded-[10px] pr-3 text-left transition-colors max-md:h-16",
                    selected ? "bg-muted" : "hover:bg-muted/50",
                  )}
                >
                  <ProgramTile
                    program={status.job?.program || node.effective_program}
                    size={32}
                    className={cn(selected && "bg-background")}
                  />
                  <div className="min-w-0 flex-1 overflow-hidden">
                    <div className="truncate font-medium text-sm leading-5">{node.role}</div>
                    <div className="truncate text-muted-foreground text-[13px] leading-[18px]">
                      {status.line}
                    </div>
                  </div>
                  <StatusDot tone={status.tone} />
                </button>
              </li>
            );
          })}
        </ul>
      </ScrollArea>
    </aside>
  );
}
