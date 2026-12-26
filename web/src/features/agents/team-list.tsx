import { ChevronRight } from "lucide-react";
import type { AgentProposal, TeamNode } from "@/api/types";
import { ScrollArea } from "@/components/layout";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { buildTree, type TreeItem } from "./logic";
import { ProposalCard } from "./proposal-card";
import { type AgentLiveStatus, ProgramTile, StatusDot } from "./status";

interface TeamListProps {
  nodes: readonly TeamNode[];
  standaloneNodes?: readonly TeamNode[];
  statuses: ReadonlyMap<string, AgentLiveStatus>;
  unreadAgentIds?: ReadonlySet<string>;
  selectedId: string | null;
  onSelect: (node: TeamNode) => void;
  phone?: boolean;
  projectId?: string;
  canManageProposals?: boolean;
  proposals?: readonly AgentProposal[];
  className?: string;
}

/** Indented team tree list with curved rails matching As.png and P1.png. */
export function TeamList({
  nodes,
  standaloneNodes = [],
  statuses,
  unreadAgentIds,
  selectedId,
  onSelect,
  phone = false,
  projectId,
  canManageProposals = false,
  proposals = [],
  className,
}: TeamListProps) {
  const roots = buildTree(nodes);

  const renderItem = (item: TreeItem, isLast: boolean) => {
    const { node, depth, children } = item;
    const status = statuses.get(node.agent_id) ?? {
      tone: "idle" as const,
      line: t("agents.state.free"),
      job: null,
      issue: null,
    };
    const selected = !phone && node.id === selectedId;
    const unread = Boolean(unreadAgentIds?.has(node.agent_id));
    const showRail = depth > 0;
    const indentNext = depth < 3;

    return (
      <li key={node.id} className="relative min-w-0">
        {showRail && (
          <>
            <span
              aria-hidden="true"
              className={cn(
                "pointer-events-none absolute top-0 left-[-6px] w-3 rounded-bl-[9px] border-b-[1.5px] border-l-[1.5px] border-border",
                phone ? "h-8" : "h-[29px]",
              )}
            />
            {!isLast && (
              <span
                aria-hidden="true"
                className="pointer-events-none absolute top-[20px] bottom-0 left-[-6px] border-l-[1.5px] border-border"
              />
            )}
          </>
        )}
        <button
          type="button"
          onClick={() => onSelect(node)}
          aria-current={selected ? "true" : undefined}
          className={cn(
            "flex w-full min-w-0 items-center gap-3 overflow-hidden rounded-[12px] px-3 text-left transition-colors",
            phone ? "min-h-16 py-2.5" : "min-h-[58px] py-2",
            selected ? "bg-muted" : "hover:bg-muted/50",
          )}
        >
          <ProgramTile
            program={status.job?.program || node.effective_program}
            size={36}
            className={cn(selected && "bg-background")}
          />
          <div className="min-w-0 flex-1 overflow-hidden">
            <div className="truncate font-semibold text-sm leading-5">{node.role}</div>
            <div className="flex items-center gap-1.5 text-muted-foreground text-[13px] leading-[18px]">
              <StatusDot tone={status.tone} />
              <span className="truncate tabular-nums" title={status.line}>
                {status.headline ?? status.line}
              </span>
            </div>
            {status.meta && (
              <div className="truncate pl-[13px] text-muted-foreground text-xs leading-4 tabular-nums">
                {status.meta}
              </div>
            )}
          </div>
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
          {phone && (
            <ChevronRight aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
          )}
        </button>
        {children.length > 0 && (
          <ul
            className={cn("relative grid min-w-0 grid-cols-1", indentNext ? "pl-[26px]" : "pl-3")}
          >
            {children.map((child, index) => renderItem(child, index === children.length - 1))}
          </ul>
        )}
      </li>
    );
  };

  return (
    <aside className={cn("flex min-h-0 flex-col", className)}>
      <ScrollArea>
        <ul className={cn("grid min-w-0 grid-cols-1 gap-0.5 py-3", phone ? "px-2.5" : "px-2.5")}>
          {roots.map((root, index) => renderItem(root, index === roots.length - 1))}
          {standaloneNodes.map((node) => renderItem({ node, depth: 0, children: [] }, true))}
        </ul>
        {projectId && proposals.length > 0 && (
          <div className="mt-1 grid gap-2 px-2.5 pb-4">
            {proposals.map((proposal) => (
              <ProposalCard
                key={proposal.id}
                projectId={projectId}
                proposal={proposal}
                canManage={canManageProposals}
              />
            ))}
          </div>
        )}
      </ScrollArea>
    </aside>
  );
}
