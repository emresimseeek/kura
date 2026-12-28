import { Link, useNavigate } from "@tanstack/react-router";
import { ArrowUpRight, Check, ChevronDown, ChevronLeft, ChevronRight, Server } from "lucide-react";
import { type KeyboardEvent, type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { toast } from "sonner";
import { useCreateQuickTeamAgent, useCreateTeamNode } from "@/api/runners";
import type {
  Member,
  QuickTeamAgentResult,
  Runner,
  RunnerModel,
  RunnerProgramName,
  TeamNode,
} from "@/api/types";
import { findAgentProgram, ProgramLogo } from "@/components/agent-programs";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Spinner, SpinnerIcon } from "@/components/ui/spinner";
import { t } from "@/i18n";
import { errorMessage } from "@/lib/errors";
import { cn } from "@/lib/utils";

const runnerProgramOrder: readonly RunnerProgramName[] = [
  "claude code",
  "codex",
  "antigravity",
  "opencode",
];

export interface ProgramOffering {
  key: string;
  program: RunnerProgramName;
  label: string;
  runnerId: string;
  runnerName: string;
  showRunnerName: boolean;
  signedIn: boolean;
  models: readonly RunnerModel[];
  defaultModel?: RunnerModel;
}

function runnerOfferSignature(runner: Runner): string {
  const parts: string[] = [];
  for (const prog of runnerProgramOrder) {
    const info = runner.programs[prog];
    if (!info?.version) continue;
    const signedIn = info.signed_in && !info.signed_out ? "1" : "0";
    const models = (info.models ?? [])
      .map((m) => m.id)
      .sort()
      .join(",");
    parts.push(`${prog}:${signedIn}:${models}`);
  }
  return parts.join("|");
}

function lastUsedByProgram(
  nodes: readonly TeamNode[],
  members: readonly Member[],
  accountId: string,
): Map<string, number> {
  const scores = new Map<string, number>();
  for (const node of nodes) {
    const prog = node.effective_program?.toLowerCase();
    if (!prog) continue;
    scores.set(prog, Math.max(scores.get(prog) ?? 0, node.updated_at));
  }
  for (const m of members) {
    const u = m.user;
    if (u.kind !== "agent" || u.program_of || u.owner_id !== accountId) continue;
    const prog = u.program?.toLowerCase();
    if (!prog) continue;
    scores.set(prog, Math.max(scores.get(prog) ?? 0, u.updated_at));
  }
  return scores;
}

/**
 * Builds the ordered list of runner program rows for the two-click Add agent menu:
 * signed-in and most recently used first, other signed-in next, signed-out last.
 * Runner name is shown only when multiple runners differ in what they offer.
 */
export function buildProgramOfferings(
  runners: readonly Runner[],
  nodes: readonly TeamNode[],
  members: readonly Member[],
  accountId: string,
): ProgramOffering[] {
  if (runners.length === 0) return [];
  const usedAt = lastUsedByProgram(nodes, members, accountId);

  const uniqueSigs = new Set(runners.map(runnerOfferSignature));
  const runnersDiffer = runners.length > 1 && uniqueSigs.size > 1;

  const items: ProgramOffering[] = [];
  if (runnersDiffer) {
    for (const runner of runners) {
      const installed = runnerProgramOrder.filter((p) => Boolean(runner.programs[p]?.version));
      for (const prog of installed) {
        const info = runner.programs[prog];
        if (!info) continue;
        const models = info.models ?? [];
        const defaultModel = firstModel(models, prog, nodes);
        items.push({
          key: `${runner.id}:${prog}`,
          program: prog,
          label: findAgentProgram(prog)?.label ?? prog,
          runnerId: runner.id,
          runnerName: runner.name,
          showRunnerName: true,
          signedIn: Boolean(info.signed_in && !info.signed_out),
          models,
          defaultModel,
        });
      }
    }
  } else {
    const anyReported = runners.some((r) =>
      runnerProgramOrder.some((p) => Boolean(r.programs[p]?.version)),
    );
    if (!anyReported) {
      const primary = runners[0];
      if (!primary) return [];
      for (const prog of runnerProgramOrder) {
        items.push({
          key: prog,
          program: prog,
          label: findAgentProgram(prog)?.label ?? prog,
          runnerId: primary.id,
          runnerName: primary.name,
          showRunnerName: false,
          signedIn: false,
          models: [],
        });
      }
    } else {
      for (const prog of runnerProgramOrder) {
        const withProg = runners.filter((r) => Boolean(r.programs[prog]?.version));
        if (withProg.length === 0) continue;
        const best =
          withProg.find(
            (r) => r.online && r.programs[prog]?.signed_in && !r.programs[prog]?.signed_out,
          ) ??
          withProg.find((r) => r.programs[prog]?.signed_in && !r.programs[prog]?.signed_out) ??
          withProg.find((r) => r.online) ??
          withProg[0];
        if (!best) continue;
        const info = best.programs[prog];
        if (!info) continue;
        const models = info.models ?? [];
        const defaultModel = firstModel(models, prog, nodes);
        items.push({
          key: prog,
          program: prog,
          label: findAgentProgram(prog)?.label ?? prog,
          runnerId: best.id,
          runnerName: best.name,
          showRunnerName: false,
          signedIn: Boolean(info.signed_in && !info.signed_out),
          models,
          defaultModel,
        });
      }
    }
  }

  const baseIdx = new Map<string, number>(runnerProgramOrder.map((p, idx) => [p, idx]));

  return items.sort((a, b) => {
    if (a.signedIn !== b.signedIn) return a.signedIn ? -1 : 1;
    const ua = usedAt.get(a.program) ?? 0;
    const ub = usedAt.get(b.program) ?? 0;
    if (ua !== ub) return ub - ua;
    const oa = baseIdx.get(a.program) ?? 99;
    const ob = baseIdx.get(b.program) ?? 99;
    if (oa !== ob) return oa - ob;
    return a.runnerName.localeCompare(b.runnerName);
  });
}

/** The model of the agent that was changed last in this team, otherwise the usual one of the program. */
function firstModel(
  models: readonly RunnerModel[],
  program: RunnerProgramName,
  nodes: readonly TeamNode[],
): RunnerModel | undefined {
  const last = nodes
    .filter((node) => node.effective_program?.toLowerCase() === program)
    .sort((a, b) => b.updated_at - a.updated_at)[0];
  return models.find((m) => m.id === last?.effective_model) ?? models.find((m) => m.default);
}

function joinList(items: readonly string[]): string {
  if (items.length <= 1) return items[0] ?? "";
  return t("agents.addMenu.listAnd", {
    head: items.slice(0, -1).join(", "),
    last: items[items.length - 1] ?? "",
  });
}

export function formatSettingsChangedMessage(topName: string, changed: readonly string[]): string {
  const parts: string[] = [];
  if (changed.includes("agents_run") && changed.length === 1) {
    parts.push(t("agents.addMenu.item.run"));
  }
  if (changed.includes("agents_plans")) {
    parts.push(t("agents.addMenu.item.answer"));
    parts.push(t("agents.addMenu.item.plans"));
  }
  if (changed.includes("agents_reviewer_id")) {
    parts.push(t("agents.addMenu.item.review"));
  }
  if (changed.includes("agents_merge")) {
    parts.push(
      t(
        changed.includes("agents_rights")
          ? "agents.addMenu.item.mergeWithRights"
          : "agents.addMenu.item.merge",
      ),
    );
  }
  if (changed.includes("agents_side") && parts.length === 0) {
    parts.push(t("agents.addMenu.item.side"));
  }
  if (parts.length === 0) return "";
  return t("agents.addMenu.settingsChanged", { name: topName, items: joinList(parts) });
}

function formatNeedsManagerMessage(needs: readonly string[]): string {
  const labels = needs.map((key) => {
    switch (key) {
      case "agents_run":
      case "agents_plans":
      case "agents_side":
      case "agents_reviewer_id":
      case "agents_merge":
      case "agents_rights":
        return t(`agents.addMenu.setting.${key}` as "agents.addMenu.setting.agents_run");
      default:
        return key;
    }
  });
  return t("agents.addMenu.needsManager", { items: labels.join(", ") });
}

interface AddAgentMenuProps {
  workspaceSlug: string;
  projectKey: string;
  projectId: string;
  accountId: string;
  runners: readonly Runner[];
  nodes: readonly TeamNode[];
  members: readonly Member[];
  parentId?: string | null;
  align?: "start" | "center" | "end";
  side?: "top" | "right" | "bottom" | "left";
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  onAdded: (node: TeamNode) => void;
  children: ReactNode;
}

type MenuView = { kind: "main" } | { kind: "models"; offeringKey: string } | { kind: "existing" };

export function AddAgentMenu({
  workspaceSlug,
  projectKey,
  projectId,
  accountId,
  runners,
  nodes,
  members,
  parentId = null,
  align = "end",
  side = "bottom",
  open: controlledOpen,
  onOpenChange: controlledOnOpenChange,
  onAdded,
  children,
}: AddAgentMenuProps) {
  const navigate = useNavigate();
  const createQuick = useCreateQuickTeamAgent(projectId);
  const createNode = useCreateTeamNode(projectId);

  const [internalOpen, setInternalOpen] = useState(false);
  const open = controlledOpen ?? internalOpen;
  const setOpen = (next: boolean) => {
    controlledOnOpenChange?.(next);
    if (controlledOpen === undefined) setInternalOpen(next);
  };

  const [view, setView] = useState<MenuView>({ kind: "main" });
  const [selectedModels, setSelectedModels] = useState<Record<string, string>>({});
  const [activeIndex, setActiveIndex] = useState(0);
  const [pendingKey, setPendingKey] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const creatingRef = useRef(false);
  const listRef = useRef<HTMLDivElement>(null);

  const offerings = useMemo(
    () => buildProgramOfferings(runners, nodes, members, accountId),
    [accountId, members, nodes, runners],
  );

  const existingAgents = useMemo(() => {
    const inTeam = new Set(nodes.map((n) => n.agent_id));
    return members
      .map((m) => m.user)
      .filter(
        (u) =>
          u.kind === "agent" &&
          !u.program_of &&
          u.owner_id === accountId &&
          u.disabled_at === null &&
          u.agent_type === "runner" &&
          !inTeam.has(u.id),
      );
  }, [accountId, members, nodes]);

  useEffect(() => {
    if (open) {
      setView({ kind: "main" });
      setActiveIndex(0);
      setError(null);
      setPendingKey(null);
      creatingRef.current = false;
      requestAnimationFrame(() => listRef.current?.focus());
    }
  }, [open]);

  const currentOffering =
    view.kind === "models" ? offerings.find((o) => o.key === view.offeringKey) : undefined;

  const modelFor = (offering: ProgramOffering): RunnerModel | undefined => {
    if (Object.hasOwn(selectedModels, offering.key)) {
      const pickedId = selectedModels[offering.key];
      if (!pickedId) return undefined;
      return offering.models.find((m) => m.id === pickedId);
    }
    return offering.defaultModel;
  };

  const notifyProjectChanges = (res: QuickTeamAgentResult, createdNode: TeamNode) => {
    const goSettings = () => {
      void navigate({
        to: "/settings/w/$slug/p/$projectKey/agents",
        params: { slug: workspaceSlug, projectKey },
      });
    };
    const rootNode = nodes.find((n) => n.parent_id === null) ?? createdNode;
    const interesting = res.project_changed.filter(
      (k) =>
        k === "agents_plans" ||
        k === "agents_side" ||
        k === "agents_reviewer_id" ||
        k === "agents_merge" ||
        k === "agents_rights",
    );
    if (interesting.length > 0) {
      const msg = formatSettingsChangedMessage(rootNode.role, res.project_changed);
      if (msg) {
        toast(msg, {
          id: `team-settings-${projectId}`,
          position: "top-center",
          action: { label: t("agents.addMenu.settingsChangedChange"), onClick: goSettings },
        });
      }
      return;
    }
    if (res.needs_manager && res.needs_manager.length > 0) {
      toast(formatNeedsManagerMessage(res.needs_manager), {
        id: `team-needs-manager-${projectId}`,
        position: "top-center",
      });
    }
  };

  const backHref = `/w/${workspaceSlug}/p/${projectKey}/agents`;

  const goSignIn = (offering: ProgramOffering) => {
    setOpen(false);
    void navigate({
      to: "/settings/runners",
      search: {
        signIn: offering.program,
        runner: offering.runnerId,
        back: backHref,
      } as never,
    });
  };

  const handlePickOffering = async (offering: ProgramOffering) => {
    if (!offering.signedIn) {
      goSignIn(offering);
      return;
    }
    if (creatingRef.current) return;
    creatingRef.current = true;
    setPendingKey(offering.key);
    setError(null);
    try {
      const chosen = modelFor(offering);
      const nameLabel = chosen?.label || undefined;
      const res = await createQuick.mutateAsync({
        program: offering.program,
        // Always the one that the row shows.
        model: chosen?.id ?? "",
        ...(nameLabel ? { name: nameLabel } : {}),
        ...(offering.showRunnerName ? { runner_id: offering.runnerId } : {}),
        ...(parentId ? { parent_id: parentId } : {}),
      });
      setOpen(false);
      notifyProjectChanges(res, res.node);
      onAdded(res.node);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      creatingRef.current = false;
      setPendingKey(null);
    }
  };

  const handlePickExisting = async (agent: Member["user"]) => {
    if (creatingRef.current) return;
    creatingRef.current = true;
    setPendingKey(`existing:${agent.id}`);
    setError(null);
    try {
      const root = nodes.find((n) => n.parent_id === null);
      const resolvedParent = parentId ?? root?.id ?? null;
      const position = nodes.filter((n) => (n.parent_id ?? null) === resolvedParent).length;
      const node = await createNode.mutateAsync({
        agent_id: agent.id,
        role: agent.name,
        parent_id: resolvedParent,
        position,
      });
      setOpen(false);
      onAdded(node);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      creatingRef.current = false;
      setPendingKey(null);
    }
  };

  // Compute keyboard row count for current view.
  const mainCount =
    runners.length === 0 ? 1 : offerings.length + (existingAgents.length > 0 ? 1 : 0);
  const modelsCount = currentOffering ? currentOffering.models.length + 1 : 0;
  const existingCount = existingAgents.length;

  const openModelsView = (offering: ProgramOffering) => {
    if (!offering.signedIn || creatingRef.current) return;
    setError(null);
    const currentId = Object.hasOwn(selectedModels, offering.key)
      ? selectedModels[offering.key]
      : (offering.defaultModel?.id ?? "");
    const modelIdx = currentId ? offering.models.findIndex((m) => m.id === currentId) : -1;
    setView({ kind: "models", offeringKey: offering.key });
    setActiveIndex(modelIdx >= 0 ? modelIdx + 1 : 0);
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key === "Escape") {
      if (view.kind !== "main") {
        event.preventDefault();
        event.stopPropagation();
        setView({ kind: "main" });
        setActiveIndex(0);
      }
      return;
    }
    if (event.key === "ArrowLeft" && view.kind !== "main") {
      event.preventDefault();
      setView({ kind: "main" });
      setActiveIndex(0);
      return;
    }
    const count =
      view.kind === "main" ? mainCount : view.kind === "models" ? modelsCount : existingCount;
    if (count === 0) return;

    if (event.key === "ArrowDown") {
      event.preventDefault();
      setActiveIndex((idx) => (idx + 1) % count);
      return;
    }
    if (event.key === "ArrowUp") {
      event.preventDefault();
      setActiveIndex((idx) => (idx - 1 + count) % count);
      return;
    }
    if (event.key === "ArrowRight" && view.kind === "main" && runners.length > 0) {
      const target = offerings[activeIndex];
      if (target?.signedIn) {
        event.preventDefault();
        openModelsView(target);
      }
      return;
    }
    if (event.key === "Enter") {
      event.preventDefault();
      if (view.kind === "main") {
        if (runners.length === 0) {
          setOpen(false);
          void navigate({ to: "/settings/runners" });
          return;
        }
        if (activeIndex < offerings.length) {
          const offering = offerings[activeIndex];
          if (offering) void handlePickOffering(offering);
        } else if (existingAgents.length > 0) {
          setView({ kind: "existing" });
          setActiveIndex(0);
        }
        return;
      }
      if (view.kind === "models" && currentOffering) {
        if (activeIndex === 0) {
          setSelectedModels((prev) => ({ ...prev, [currentOffering.key]: "" }));
        } else {
          const model = currentOffering.models[activeIndex - 1];
          if (model) {
            setSelectedModels((prev) => ({ ...prev, [currentOffering.key]: model.id }));
          }
        }
        setView({ kind: "main" });
        const backIdx = offerings.findIndex((o) => o.key === currentOffering.key);
        setActiveIndex(Math.max(backIdx, 0));
        return;
      }
      if (view.kind === "existing") {
        const agent = existingAgents[activeIndex];
        if (agent) void handlePickExisting(agent);
      }
    }
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>{children}</PopoverTrigger>
      <PopoverContent
        align={align}
        side={side}
        sideOffset={8}
        onEscapeKeyDown={(event) => {
          if (view.kind !== "main") {
            event.preventDefault();
            const backIdx =
              view.kind === "models"
                ? Math.max(
                    offerings.findIndex((o) => o.key === view.offeringKey),
                    0,
                  )
                : offerings.length;
            setView({ kind: "main" });
            setActiveIndex(backIdx);
          }
        }}
        className="w-[344px] rounded-[14px] border bg-popover p-2 shadow-[0_20px_50px_rgb(0_0_0/0.22)] ring-0 dark:shadow-[0_20px_50px_rgb(0_0_0/0.55)]"
      >
        <div
          ref={listRef}
          role="menu"
          tabIndex={-1}
          aria-label={t("agents.addAgent")}
          onKeyDown={handleKeyDown}
          className="outline-none"
        >
          {view.kind === "main" &&
            (runners.length === 0 ? (
              <Link
                to="/settings/runners"
                role="menuitem"
                onClick={() => setOpen(false)}
                className={cn(
                  "grid min-h-12 w-full grid-cols-[20px_1fr_auto] items-center gap-3 rounded-[9px] px-3 text-left font-medium text-sm transition-colors",
                  activeIndex === 0 ? "bg-muted" : "hover:bg-muted",
                )}
              >
                <Server aria-hidden="true" className="size-[18px] text-muted-foreground" />
                <span className="truncate">{t("agents.addMenu.connectRunner")}</span>
                <ArrowUpRight aria-hidden="true" className="size-3.5 text-muted-foreground" />
              </Link>
            ) : (
              <>
                <div className="grid gap-0.5">
                  {offerings.map((offering, index) => {
                    const chosenModel = modelFor(offering);
                    const modelLabel = chosenModel
                      ? chosenModel.label || chosenModel.id
                      : t("agents.addMenu.defaultModel");
                    const isActive = activeIndex === index;
                    const isPending = pendingKey === offering.key;
                    const isBusy = pendingKey !== null;
                    return (
                      <div
                        key={offering.key}
                        className={cn(
                          "grid min-h-12 w-full grid-cols-[1fr_auto] items-center gap-2 rounded-[9px] px-3 text-sm transition-colors",
                          isActive && "bg-muted",
                          isBusy && !isPending && "opacity-60",
                        )}
                      >
                        <button
                          type="button"
                          role="menuitem"
                          aria-disabled={isBusy}
                          disabled={isBusy}
                          onMouseEnter={() => setActiveIndex(index)}
                          onClick={() => void handlePickOffering(offering)}
                          className="grid min-h-12 min-w-0 grid-cols-[20px_1fr] items-center gap-3 text-left font-medium outline-none"
                        >
                          <ProgramLogo program={offering.program} className="size-[18px]" />
                          <span className="flex min-w-0 items-center gap-2">
                            <span className="truncate">{offering.label}</span>
                            {offering.showRunnerName && (
                              <span className="shrink-0 font-normal text-muted-foreground text-xs">
                                {offering.runnerName}
                              </span>
                            )}
                          </span>
                        </button>
                        {isPending ? (
                          <Spinner
                            aria-label={t("agents.addMenu.creating")}
                            className="text-muted-foreground"
                          />
                        ) : offering.signedIn ? (
                          <button
                            type="button"
                            disabled={isBusy}
                            aria-label={t("agents.addMenu.modelsFor", { program: offering.label })}
                            onMouseEnter={() => setActiveIndex(index)}
                            onClick={(event) => {
                              event.stopPropagation();
                              openModelsView(offering);
                            }}
                            className="-mr-1.5 flex h-8 max-w-[152px] items-center gap-1.5 rounded-md px-1.5 font-normal text-muted-foreground text-[13px] transition-colors hover:bg-background/60 hover:text-foreground"
                          >
                            <span className="truncate">{modelLabel}</span>
                            <ChevronDown aria-hidden="true" className="size-3.5 shrink-0" />
                          </button>
                        ) : (
                          <button
                            type="button"
                            onMouseEnter={() => setActiveIndex(index)}
                            onClick={() => goSignIn(offering)}
                            className="flex h-8 items-center gap-1.5 font-normal text-muted-foreground text-[13px] transition-colors hover:text-foreground"
                          >
                            <span>{t("agents.addMenu.signIn")}</span>
                            <ArrowUpRight aria-hidden="true" className="size-3.5 shrink-0" />
                          </button>
                        )}
                      </div>
                    );
                  })}
                </div>
                {existingAgents.length > 0 && (
                  <>
                    <div className="my-1.5 border-t" />
                    <button
                      type="button"
                      role="menuitem"
                      onMouseEnter={() => setActiveIndex(offerings.length)}
                      onClick={() => {
                        setError(null);
                        setView({ kind: "existing" });
                        setActiveIndex(0);
                      }}
                      className={cn(
                        "flex min-h-10 w-full items-center justify-between gap-2 rounded-[9px] px-3 text-left text-muted-foreground text-[13px] transition-colors hover:bg-muted hover:text-foreground",
                        activeIndex === offerings.length && "bg-muted text-foreground",
                      )}
                    >
                      <span className="truncate">{t("agents.addMenu.existing")}</span>
                      <ChevronRight aria-hidden="true" className="size-3.5 shrink-0" />
                    </button>
                  </>
                )}
              </>
            ))}

          {view.kind === "models" && currentOffering && (
            <div className="grid gap-0.5">
              <div className="mb-1 border-b pb-1">
                <button
                  type="button"
                  onClick={() => {
                    setView({ kind: "main" });
                    setActiveIndex(
                      Math.max(
                        offerings.findIndex((o) => o.key === currentOffering.key),
                        0,
                      ),
                    );
                  }}
                  className="flex min-h-10 w-full items-center gap-2 rounded-[9px] px-2 text-left font-medium text-sm hover:bg-muted"
                >
                  <ChevronLeft aria-hidden="true" className="size-4 text-muted-foreground" />
                  <ProgramLogo program={currentOffering.program} className="size-4" />
                  <span className="truncate">{currentOffering.label}</span>
                </button>
              </div>
              <button
                type="button"
                role="menuitem"
                onMouseEnter={() => setActiveIndex(0)}
                onClick={() => {
                  setSelectedModels((prev) => ({ ...prev, [currentOffering.key]: "" }));
                  setView({ kind: "main" });
                  const idx = offerings.findIndex((o) => o.key === currentOffering.key);
                  setActiveIndex(Math.max(idx, 0));
                }}
                className={cn(
                  "flex min-h-10 w-full items-center justify-between gap-2 rounded-[9px] px-3 text-left text-sm transition-colors",
                  activeIndex === 0 ? "bg-muted" : "hover:bg-muted",
                )}
              >
                <span className="truncate">{t("agents.addMenu.defaultModel")}</span>
                {(Object.hasOwn(selectedModels, currentOffering.key)
                  ? selectedModels[currentOffering.key] === ""
                  : !currentOffering.defaultModel) && (
                  <Check aria-hidden="true" className="size-4 shrink-0" />
                )}
              </button>
              {currentOffering.models.length === 0 ? (
                <p className="px-3 py-2 text-muted-foreground text-xs">
                  {t("agents.addMenu.noModels")}
                </p>
              ) : (
                currentOffering.models.map((model, idx) => {
                  const rowIndex = idx + 1;
                  const isChecked = Object.hasOwn(selectedModels, currentOffering.key)
                    ? selectedModels[currentOffering.key] === model.id
                    : Boolean(model.default);
                  return (
                    <button
                      key={model.id}
                      type="button"
                      role="menuitem"
                      onMouseEnter={() => setActiveIndex(rowIndex)}
                      onClick={() => {
                        setSelectedModels((prev) => ({
                          ...prev,
                          [currentOffering.key]: model.id,
                        }));
                        setView({ kind: "main" });
                        const backIdx = offerings.findIndex((o) => o.key === currentOffering.key);
                        setActiveIndex(Math.max(backIdx, 0));
                      }}
                      className={cn(
                        "flex min-h-10 w-full items-center justify-between gap-2 rounded-[9px] px-3 text-left text-sm transition-colors",
                        activeIndex === rowIndex ? "bg-muted" : "hover:bg-muted",
                      )}
                    >
                      <span className="truncate">{model.label || model.id}</span>
                      {isChecked && <Check aria-hidden="true" className="size-4 shrink-0" />}
                    </button>
                  );
                })
              )}
            </div>
          )}

          {view.kind === "existing" && (
            <div className="grid gap-0.5">
              <div className="mb-1 border-b pb-1">
                <button
                  type="button"
                  onClick={() => {
                    setView({ kind: "main" });
                    setActiveIndex(offerings.length);
                  }}
                  className="flex min-h-10 w-full items-center gap-2 rounded-[9px] px-2 text-left font-medium text-sm hover:bg-muted"
                >
                  <ChevronLeft aria-hidden="true" className="size-4 text-muted-foreground" />
                  <span className="truncate">{t("agents.addMenu.existing")}</span>
                </button>
              </div>
              {existingAgents.map((agent, idx) => {
                const isPending = pendingKey === `existing:${agent.id}`;
                return (
                  <button
                    key={agent.id}
                    type="button"
                    role="menuitem"
                    disabled={pendingKey !== null}
                    onMouseEnter={() => setActiveIndex(idx)}
                    onClick={() => void handlePickExisting(agent)}
                    className={cn(
                      "grid min-h-10 w-full grid-cols-[20px_1fr_auto] items-center gap-3 rounded-[9px] px-3 text-left text-sm transition-colors",
                      activeIndex === idx ? "bg-muted" : "hover:bg-muted",
                    )}
                  >
                    <ProgramLogo program={agent.program ?? ""} className="size-4" />
                    <span className="truncate font-medium">{agent.name}</span>
                    {isPending && <SpinnerIcon className="text-muted-foreground" />}
                  </button>
                );
              })}
            </div>
          )}

          {error && (
            <p role="alert" className="mt-1.5 border-t px-3 pt-2 text-[var(--tag-red)] text-xs">
              {error}
            </p>
          )}
        </div>
      </PopoverContent>
    </Popover>
  );
}
