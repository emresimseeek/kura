import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { Bot, Check, ChevronLeft, Plus, Trash2 } from "lucide-react";
import {
  type KeyboardEvent,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useAccount } from "@/api/account";
import { useIssues } from "@/api/issues";
import { useMembers } from "@/api/members";
import { canManageProject, canWriteProject } from "@/api/projects";
import {
  useDeleteTeamNode,
  useProjectProposals,
  useProjectTalks,
  useProjectTeam,
  useProjectTeams,
  useRunners,
} from "@/api/runners";
import type { AgentJob, ProjectTalk, TalkWaiter, TeamNode } from "@/api/types";
import { findAgentProgram, ProgramLogo } from "@/components/agent-programs";
import { Choice } from "@/components/choice";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { RowMenu } from "@/components/row-menu";
import { Button } from "@/components/ui/button";
import { DropdownMenuItem, DropdownMenuSeparator } from "@/components/ui/dropdown-menu";
import { WidthEdge } from "@/components/width-edge";
import { TopBar, useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatCompact } from "@/lib/format";
import { cn } from "@/lib/utils";
import { AddAgentMenu } from "../add-agent-menu";
import { BrainView } from "../brain-view";
import { TeamCanvas } from "../canvas";
import {
  isPhoneLayout,
  panelLimits,
  panelWidthStore,
  resolveLeftMode,
  resolvePanelWidth,
  type TeamDisplayMode,
} from "../layout";
import { agentFieldPermissions, flattenTree, layoutTree } from "../logic";
import { RunView } from "../run-view";
import type { AgentsSearch, AgentTab } from "../search";
import { AgentSettingsView } from "../settings-view";
import { AgentsScreenSkeleton } from "../skeletons";
import { type AgentLiveStatus, deriveAgentStatus } from "../status";
import { TalkView } from "../talk-view";
import { TeamList } from "../team-list";

const ownTabs: readonly AgentTab[] = ["talk", "runs", "brain", "settings"];

function PanelAgentLogo({ program }: { program: string | null | undefined }) {
  const known = findAgentProgram(program);
  if (known) {
    return <ProgramLogo program={known.id} className="size-[18px]" />;
  }
  return <Bot aria-hidden="true" className="size-[18px] shrink-0 text-muted-foreground" />;
}

function talkFallbackNode(talk: ProjectTalk, projectId: string, ownerId: string): TeamNode {
  return {
    id: `talk-${talk.id}`,
    project_id: projectId,
    team_of: ownerId,
    role: talk.agent_name,
    purpose: "",
    duty: "works",
    effective_duty: "works",
    has_children: false,
    agent_id: talk.agent_id,
    agent_name: talk.agent_name,
    owner_id: ownerId,
    parent_id: null,
    position: 0,
    program: null,
    model: null,
    effort: null,
    instructions: null,
    created_at: talk.created_at,
    updated_at: talk.updated_at,
    effective_program: talk.job?.program ?? "",
    effective_model: "",
    effective_effort: "",
    effective_instructions: "",
    has_setup: talk.has_setup,
    setup_enabled: false,
    has_runner: false,
    active_job: talk.job ?? undefined,
    tokens_today: 0,
  };
}

export default function ProjectAgentsPageRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const account = useAccount();
  const navigate = useNavigate();
  const search = useSearch({ strict: false }) as AgentsSearch;

  const canWrite = canWriteProject(project);
  const canManage = canManageProject(project);

  const rawOf = search.of;
  const isOtherTeam = Boolean(rawOf && rawOf !== account.id);
  const canEditOwnTeam = canWrite && !isOtherTeam && project.archived_at === null;

  const runnersQuery = useRunners();
  const membersQuery = useMembers(workspace.id);
  const teamsQuery = useProjectTeams(project.id);
  const teamQuery = useProjectTeam(project.id, isOtherTeam ? rawOf : undefined);
  const talksQuery = useProjectTalks(project.id, !isOtherTeam);
  const proposalsQuery = useProjectProposals(project.id, "open", !isOtherTeam);
  const issuesQuery = useIssues(workspace.id, { project_id: project.id, limit: 200 });
  const deleteNode = useDeleteTeamNode(project.id);

  const [removingNode, setRemovingNode] = useState<TeamNode | null>(null);
  const [areaEl, setAreaEl] = useState<HTMLDivElement | null>(null);
  const [containerWidth, setContainerWidth] = useState<number | null>(null);
  const [draggingPanelWidth, setDraggingPanelWidth] = useState<number | null>(null);
  const storedPanelWidth = panelWidthStore.use();
  const prevLeftModeRef = useRef<TeamDisplayMode | null>(null);
  const openedFromListRef = useRef(false);
  const tabRefs = useRef(new Map<AgentTab, HTMLButtonElement | null>());

  const teams = teamsQuery.data ?? [];
  const otherTeams = teams.filter((team) => team.user_id !== account.id);
  const nodes = teamQuery.data ?? [];
  const members = membersQuery.data ?? [];
  const talks = isOtherTeam ? [] : (talksQuery.data ?? []);
  const issues = issuesQuery.data?.items ?? [];
  const proposals = isOtherTeam ? [] : (proposalsQuery.data ?? []);
  const runners = runnersQuery.data ?? [];

  const standaloneNodes = useMemo(() => {
    if (isOtherTeam) return [];
    const inTeam = new Set(nodes.map((node) => node.agent_id));
    return talks
      .filter(
        (talk) =>
          !inTeam.has(talk.agent_id) &&
          (talk.open_questions > 0 ||
            search.agent === talk.agent_id ||
            search.agent === `talk-${talk.id}`),
      )
      .map((talk) => talkFallbackNode(talk, project.id, account.id));
  }, [account.id, isOtherTeam, nodes, project.id, search.agent, talks]);

  const flatNodes = useMemo(() => flattenTree(nodes), [nodes]);
  const explicitNode = useMemo(
    () =>
      search.agent
        ? (nodes.find((n) => n.id === search.agent || n.agent_id === search.agent) ??
          standaloneNodes.find((n) => n.id === search.agent || n.agent_id === search.agent) ??
          null)
        : null,
    [nodes, search.agent, standaloneNodes],
  );
  const selectedNode = explicitNode ?? flatNodes[0]?.node ?? standaloneNodes[0] ?? null;
  const isStandaloneTalk = Boolean(
    selectedNode && !nodes.some((node) => node.id === selectedNode.id),
  );

  const statuses = useMemo(() => {
    const map = new Map<string, AgentLiveStatus>();
    for (const node of nodes) {
      const member = members.find((m) => m.user.id === node.agent_id)?.user;
      map.set(node.agent_id, deriveAgentStatus(node, talks, issues, Boolean(member?.paused_at)));
    }
    return map;
  }, [issues, members, nodes, talks]);

  const talkJobs = useMemo(() => {
    const map = new Map<string, AgentJob | null>();
    for (const talk of talks) map.set(talk.agent_id, talk.job);
    return map;
  }, [talks]);

  const talkWaiters = useMemo(() => {
    const map = new Map<string, readonly TalkWaiter[]>();
    for (const talk of talks) map.set(talk.agent_id, talk.waiting_for ?? []);
    return map;
  }, [talks]);

  const talkByAgent = useMemo(() => {
    const map = new Map<string, ProjectTalk>();
    for (const talk of talks) map.set(talk.agent_id, talk);
    return map;
  }, [talks]);

  const unreadAgentIds = useMemo(() => {
    const set = new Set<string>();
    for (const talk of talks) {
      if (talk.unread) set.add(talk.agent_id);
    }
    return set;
  }, [talks]);

  const treeWidth = useMemo(() => layoutTree(nodes).width, [nodes]);

  const updateSearch = useCallback(
    (patch: Partial<AgentsSearch>, replace = true) => {
      void navigate({
        to: "/w/$slug/p/$projectKey/agents",
        params: { slug: workspace.slug, projectKey: project.key },
        search: {
          agent: search.agent,
          tab: search.tab,
          job: search.job,
          note: search.note,
          of: search.of,
          ...patch,
        },
        replace,
      });
    },
    [
      navigate,
      project.key,
      search.agent,
      search.job,
      search.note,
      search.of,
      search.tab,
      workspace.slug,
    ],
  );

  // Drop legacy `view` parameter from old links while keeping all other params.
  useEffect(() => {
    if (typeof window === "undefined") return;
    if (!new URLSearchParams(window.location.search).has("view")) return;
    updateSearch({}, true);
  }, [updateSearch]);

  useLayoutEffect(() => {
    if (!areaEl) return;
    const read = () => {
      const next = Math.round(areaEl.getBoundingClientRect().width);
      if (next > 0) setContainerWidth(next);
    };
    read();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(read);
    observer.observe(areaEl);
    return () => observer.disconnect();
  }, [areaEl]);

  const phone = containerWidth !== null && isPhoneLayout(containerWidth);
  const limits = panelLimits(containerWidth ?? 1024);
  const panelWidth = resolvePanelWidth(
    containerWidth ?? 1024,
    draggingPanelWidth ?? storedPanelWidth,
  );
  const leftWidth = containerWidth !== null ? Math.max(0, containerWidth - panelWidth) : 0;
  const leftMode: TeamDisplayMode =
    containerWidth === null
      ? "list"
      : resolveLeftMode(leftWidth, treeWidth, prevLeftModeRef.current);

  useEffect(() => {
    if (containerWidth !== null) {
      prevLeftModeRef.current = leftMode;
    }
  }, [containerWidth, leftMode]);

  const tab: AgentTab = isOtherTeam ? "runs" : isStandaloneTalk ? "talk" : (search.tab ?? "talk");
  const phonePaneOpen = phone && explicitNode !== null;
  const visibleTabs = isStandaloneTalk ? (["talk"] as const) : ownTabs;

  const workingCount = useMemo(
    () =>
      [...statuses.values()].filter((s) =>
        s.job ? s.job.state === "running" && !s.job.runner_away : s.tone === "running",
      ).length,
    [statuses],
  );
  const tokensToday = useMemo(
    () => nodes.reduce((sum, node) => sum + (node.tokens_today ?? 0), 0),
    [nodes],
  );

  const selectNode = (node: TeamNode, nextTab: AgentTab = tab, replace = true) => {
    const sameAgent = selectedNode?.agent_id === node.agent_id;
    updateSearch(
      {
        agent: node.agent_id,
        tab: nextTab,
        job: nextTab === "runs" && sameAgent ? search.job : undefined,
        note: nextTab === "brain" && sameAgent ? search.note : undefined,
      },
      replace,
    );
  };

  const openFromList = (node: TeamNode) => {
    if (phone) {
      openedFromListRef.current = true;
      selectNode(node, tab, false);
      return;
    }
    selectNode(node, tab, true);
  };

  const handleAddedAgent = (node: TeamNode) => {
    if (phone && !phonePaneOpen) {
      openedFromListRef.current = true;
      selectNode(node, "talk", false);
      return;
    }
    selectNode(node, "talk", true);
  };

  const handlePhoneBack = () => {
    if (openedFromListRef.current) {
      openedFromListRef.current = false;
      window.history.back();
      return;
    }
    updateSearch({ agent: undefined }, true);
  };

  const handleTabKeyDown = (event: KeyboardEvent<HTMLButtonElement>, current: AgentTab) => {
    const index = visibleTabs.indexOf(current);
    if (index === -1) return;
    let nextIndex: number | null = null;
    if (event.key === "ArrowRight") nextIndex = (index + 1) % visibleTabs.length;
    else if (event.key === "ArrowLeft")
      nextIndex = (index - 1 + visibleTabs.length) % visibleTabs.length;
    else if (event.key === "Home") nextIndex = 0;
    else if (event.key === "End") nextIndex = visibleTabs.length - 1;
    if (nextIndex === null) return;
    event.preventDefault();
    const nextTab = visibleTabs[nextIndex];
    if (!nextTab) return;
    updateSearch({ tab: nextTab }, true);
    tabRefs.current.get(nextTab)?.focus();
  };

  const teamSelect =
    otherTeams.length > 0 ? (
      <Choice
        label={t("agents.team.select")}
        size="sm"
        value={isOtherTeam ? (rawOf ?? account.id) : account.id}
        options={[
          { value: account.id, label: t("agents.team.mine") },
          ...otherTeams.map((team) => ({ value: team.user_id, label: team.name })),
        ]}
        onChange={(next) => {
          const nextOther = next !== account.id;
          openedFromListRef.current = false;
          updateSearch(
            {
              of: nextOther ? next : undefined,
              agent: undefined,
              job: undefined,
              note: undefined,
              tab: nextOther ? "runs" : "talk",
            },
            true,
          );
        }}
        className="h-7 min-w-0 max-w-44 shrink border-transparent bg-transparent text-muted-foreground shadow-none hover:bg-muted/60 hover:text-foreground data-[size=sm]:h-7 max-sm:max-w-[132px] dark:bg-transparent dark:hover:bg-muted/60"
      />
    ) : undefined;

  const compactAddButton = otherTeams.length > 0;
  const addAgentButton = canEditOwnTeam ? (
    <AddAgentMenu
      workspaceSlug={workspace.slug}
      projectKey={project.key}
      projectId={project.id}
      accountId={account.id}
      runners={runners}
      nodes={nodes}
      members={members}
      align="end"
      onAdded={handleAddedAgent}
    >
      <Button
        variant="outline"
        size="sm"
        aria-label={t("agents.addAgent")}
        className={cn(
          "shrink-0",
          compactAddButton ? "max-sm:w-8 max-sm:px-0" : "max-[359px]:w-8 max-[359px]:px-0",
        )}
      >
        <Plus aria-hidden="true" />
        <span className={compactAddButton ? "max-sm:hidden" : "max-[359px]:hidden"}>
          {t("agents.addAgent")}
        </span>
      </Button>
    </AddAgentMenu>
  ) : undefined;

  if (teamQuery.isPending || membersQuery.isPending) {
    return (
      <>
        <TopBar title={t("agents.title")} beside={teamSelect} />
        <AgentsScreenSkeleton />
      </>
    );
  }

  if (teamQuery.isError) {
    return (
      <>
        <TopBar title={t("agents.title")} beside={teamSelect} />
        <ErrorState error={teamQuery.error} onRetry={() => void teamQuery.refetch()} />
      </>
    );
  }

  // Empty states: other team shows quiet message; own team shows runner or two-click menu.
  if (nodes.length === 0 && standaloneNodes.length === 0) {
    if (isOtherTeam) {
      return (
        <>
          <TopBar title={t("agents.title")} beside={teamSelect} />
          <div className="flex flex-1 items-center justify-center p-6 text-muted-foreground text-sm">
            {t("agents.team.emptyOther")}
          </div>
        </>
      );
    }
    const needsRunner = !runnersQuery.isPending && runners.length === 0;
    return (
      <>
        <TopBar
          title={t("agents.title")}
          howTo="team"
          beside={teamSelect}
          actions={addAgentButton}
        />
        <div className="flex flex-1 items-center justify-center p-6">
          {needsRunner ? (
            <EmptyState
              icon={Bot}
              title={t("agents.addMenu.connectRunner")}
              action={
                <Button asChild>
                  <Link to="/settings/runners">{t("agents.empty.runner.action")}</Link>
                </Button>
              }
            />
          ) : (
            <EmptyState
              icon={Bot}
              title={t("agents.empty.team.title")}
              action={
                canEditOwnTeam ? (
                  <AddAgentMenu
                    workspaceSlug={workspace.slug}
                    projectKey={project.key}
                    projectId={project.id}
                    accountId={account.id}
                    runners={runners}
                    nodes={nodes}
                    members={members}
                    align="center"
                    onAdded={handleAddedAgent}
                  >
                    <Button>{t("agents.addAgent")}</Button>
                  </AddAgentMenu>
                ) : undefined
              }
            />
          )}
        </div>
      </>
    );
  }

  const perms = selectedNode
    ? agentFieldPermissions({
        accountId: account.id,
        ownerId: selectedNode.owner_id,
        projectAccess: project.access,
        projectArchived: project.archived_at !== null,
      })
    : null;

  const summaryParts = [
    workingCount > 0 ? t("agents.workingSummary", { count: workingCount }) : "",
    tokensToday > 0 ? t("agents.tokensToday", { tokens: formatCompact(tokensToday) }) : "",
  ].filter(Boolean);

  const canRemoveOther = isOtherTeam && canManage && project.archived_at === null;
  const panelLogoProgram =
    selectedNode &&
    (statuses.get(selectedNode.agent_id)?.job?.program || selectedNode.effective_program);

  const panelBody =
    selectedNode && perms ? (
      <>
        {tab === "talk" && !isOtherTeam && (
          <TalkView
            workspaceId={workspace.id}
            slug={workspace.slug}
            projectId={project.id}
            node={selectedNode}
            talkJob={talkJobs.get(selectedNode.agent_id) ?? null}
            waitingFor={talkWaiters.get(selectedNode.agent_id) ?? []}
            unread={unreadAgentIds.has(selectedNode.agent_id)}
            talkUpdatedAt={talkByAgent.get(selectedNode.agent_id)?.updated_at}
            highlightQuestionId={search.question}
            canWrite={canWrite}
            canManage={canManage}
            proposals={proposals}
            onOpenRun={(jobId) => updateSearch({ tab: "runs", job: jobId })}
          />
        )}
        {tab === "runs" && (
          <RunView
            workspaceId={workspace.id}
            slug={workspace.slug}
            projectId={project.id}
            projectKey={project.key}
            node={selectedNode}
            selectedJobId={search.job}
            onSelectJob={(jobId) => updateSearch({ job: jobId, tab: "runs" })}
            issues={issues}
            talkJob={
              isOtherTeam
                ? null
                : (talks.find((item) => item.agent_id === selectedNode.agent_id)?.job ?? null)
            }
            canWrite={canWrite && !isOtherTeam}
            canManage={canManage && !isOtherTeam}
            readOnly={isOtherTeam}
          />
        )}
        {tab === "brain" && !isOtherTeam && (
          <BrainView
            workspaceId={workspace.id}
            projectId={project.id}
            projectName={project.name}
            node={selectedNode}
            canReadCommon={perms.canReadCommonBrain}
            canReadProject={perms.canReadProjectBrain}
            canEdit={perms.canEditBrain}
            selectedNoteId={search.note}
            onSelectNote={(noteId) => updateSearch({ note: noteId })}
          />
        )}
        {tab === "settings" && !isOtherTeam && (
          <AgentSettingsView
            projectId={project.id}
            node={selectedNode}
            nodes={nodes}
            members={members}
            perms={perms}
            onRemove={() => setRemovingNode(selectedNode)}
          />
        )}
      </>
    ) : (
      <div className="flex flex-1 items-center justify-center p-8 text-muted-foreground text-sm">
        {t("agents.empty.noAgentSelected")}
      </div>
    );

  return (
    <>
      <TopBar
        title={t("agents.title")}
        howTo="team"
        beside={teamSelect}
        actions={
          <div className="flex items-center gap-3">
            {summaryParts.length > 0 && (
              <span className="text-muted-foreground text-[13px] tabular-nums @max-4xl:hidden">
                {summaryParts.join(", ")}
              </span>
            )}
            {addAgentButton}
          </div>
        }
      />

      <div ref={setAreaEl} className="relative flex min-h-0 flex-1 overflow-hidden">
        {/* Left side: tree when it fits cleanly, indented list otherwise. Hidden on phone when a chat is open. */}
        {!phonePaneOpen && (
          <div className="flex min-h-0 min-w-0 flex-1 flex-col">
            {phone || leftMode === "list" ? (
              <TeamList
                nodes={nodes}
                standaloneNodes={standaloneNodes}
                statuses={statuses}
                unreadAgentIds={unreadAgentIds}
                selectedId={phone ? null : (selectedNode?.id ?? null)}
                onSelect={openFromList}
                phone={phone}
                projectId={isOtherTeam ? undefined : project.id}
                canManageProposals={canManage && !isOtherTeam && project.archived_at === null}
                proposals={proposals}
                className="min-h-0 flex-1"
              />
            ) : (
              <TeamCanvas
                projectId={project.id}
                nodes={nodes}
                standaloneNodes={standaloneNodes}
                statuses={statuses}
                unreadAgentIds={unreadAgentIds}
                selectedNode={selectedNode}
                onSelectNode={(node) => selectNode(node, tab)}
                renderAddBelow={(node) => (
                  <AddAgentMenu
                    workspaceSlug={workspace.slug}
                    projectKey={project.key}
                    projectId={project.id}
                    accountId={account.id}
                    runners={runners}
                    nodes={nodes}
                    members={members}
                    parentId={node.id}
                    align="center"
                    onAdded={handleAddedAgent}
                  >
                    <button
                      type="button"
                      aria-label={t("agents.canvas.addBelow", { role: node.role })}
                      className="grid size-7 place-items-center rounded-full border border-foreground/30 bg-background text-foreground shadow-sm transition-colors hover:border-foreground hover:bg-muted"
                    >
                      <Plus aria-hidden="true" className="size-3.5" />
                    </button>
                  </AddAgentMenu>
                )}
                canManage={canEditOwnTeam}
                readOnly={isOtherTeam}
                proposals={proposals}
              />
            )}
          </div>
        )}

        {/* Right panel: side-by-side on desktop/tablet, full area on phone when an agent is open. */}
        {(!phone || phonePaneOpen) && (
          <section
            aria-label={selectedNode?.role ?? t("agents.title")}
            className={cn(
              "relative flex min-h-0 min-w-0 flex-col bg-background",
              phone ? "flex-1" : "shrink-0 border-l",
            )}
            style={
              phone
                ? undefined
                : containerWidth !== null
                  ? { width: panelWidth }
                  : { width: "clamp(380px, 38%, 60%)" }
            }
          >
            {!phone && (
              <WidthEdge
                label={t("agents.team.panelWidth")}
                width={panelWidth}
                min={limits.min}
                max={limits.max}
                side="right"
                left={0}
                onDrag={setDraggingPanelWidth}
                onChange={(next) => {
                  setDraggingPanelWidth(null);
                  panelWidthStore.set(next);
                }}
                onReset={() => {
                  setDraggingPanelWidth(null);
                  panelWidthStore.remove();
                }}
                className="z-20 before:absolute before:inset-y-0 before:-left-2 before:right-0 pointer-coarse:before:-left-4"
              />
            )}

            {selectedNode && perms ? (
              <>
                <header
                  className={cn(
                    "flex shrink-0 items-center gap-2.5 border-b px-(--gutter)",
                    phone ? "h-14" : "h-[52px]",
                  )}
                >
                  {phone && (
                    <IconButton
                      label={t("agents.team.backToList")}
                      onClick={handlePhoneBack}
                      className="-ml-2 shrink-0"
                    >
                      <ChevronLeft aria-hidden="true" />
                    </IconButton>
                  )}
                  <div className="flex min-w-0 flex-1 items-center gap-2.5">
                    <PanelAgentLogo program={panelLogoProgram} />
                    <span className="truncate font-semibold text-sm">{selectedNode.role}</span>
                  </div>
                  {phone ? (
                    (!isOtherTeam || canRemoveOther) && (
                      <RowMenu
                        label={t("common.actionsFor", { name: selectedNode.role })}
                        className="-mr-2 shrink-0"
                      >
                        {!isOtherTeam &&
                          visibleTabs.map((item) => (
                            <DropdownMenuItem
                              key={item}
                              onSelect={() => updateSearch({ tab: item }, true)}
                            >
                              <Check
                                aria-hidden="true"
                                className={cn("size-4", tab !== item && "opacity-0")}
                              />
                              {t(`agents.tab.${item}`)}
                            </DropdownMenuItem>
                          ))}
                        {canRemoveOther && (
                          <>
                            {!isOtherTeam && <DropdownMenuSeparator />}
                            <DropdownMenuItem
                              variant="destructive"
                              onSelect={() => setRemovingNode(selectedNode)}
                            >
                              <Trash2 aria-hidden="true" />
                              {t("agents.team.removeFromProject")}
                            </DropdownMenuItem>
                          </>
                        )}
                      </RowMenu>
                    )
                  ) : isOtherTeam ? (
                    canRemoveOther && (
                      <RowMenu
                        label={t("common.actionsFor", { name: selectedNode.role })}
                        className="-mr-2 shrink-0"
                      >
                        <DropdownMenuItem
                          variant="destructive"
                          onSelect={() => setRemovingNode(selectedNode)}
                        >
                          <Trash2 aria-hidden="true" />
                          {t("agents.team.removeFromProject")}
                        </DropdownMenuItem>
                      </RowMenu>
                    )
                  ) : (
                    <div
                      role="tablist"
                      aria-label={selectedNode.role}
                      className="-mr-2.5 flex shrink-0 items-center gap-0.5"
                    >
                      {visibleTabs.map((item) => {
                        const selected = tab === item;
                        const showUnread =
                          item === "talk" && !selected && unreadAgentIds.has(selectedNode.agent_id);
                        return (
                          <button
                            key={item}
                            ref={(el) => {
                              tabRefs.current.set(item, el);
                            }}
                            id={`agent-tab-${item}`}
                            type="button"
                            role="tab"
                            aria-selected={selected}
                            aria-controls={`agent-panel-${item}`}
                            tabIndex={selected ? 0 : -1}
                            onClick={() => updateSearch({ tab: item }, true)}
                            onKeyDown={(event) => handleTabKeyDown(event, item)}
                            className={cn(
                              "inline-flex h-[30px] items-center gap-1.5 rounded-lg px-2.5 text-[13px] transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring",
                              selected
                                ? "bg-muted font-medium text-foreground"
                                : "text-muted-foreground hover:text-foreground",
                            )}
                          >
                            {t(`agents.tab.${item}`)}
                            {showUnread && (
                              <>
                                <span
                                  data-talk-unread=""
                                  aria-hidden="true"
                                  className="size-1.5 shrink-0 rounded-full bg-primary"
                                />
                                <span className="sr-only"> {t("agents.talk.unread")}</span>
                              </>
                            )}
                          </button>
                        );
                      })}
                    </div>
                  )}
                </header>

                {isOtherTeam ? (
                  <div className="flex min-h-0 flex-1 flex-col">{panelBody}</div>
                ) : (
                  <div
                    role="tabpanel"
                    id={`agent-panel-${tab}`}
                    aria-labelledby={phone ? undefined : `agent-tab-${tab}`}
                    className="flex min-h-0 flex-1 flex-col"
                  >
                    {panelBody}
                  </div>
                )}
              </>
            ) : (
              panelBody
            )}
          </section>
        )}
      </div>

      <ConfirmDialog
        open={removingNode !== null}
        onOpenChange={(open) => !open && setRemovingNode(null)}
        title={t("agents.team.removeTitle", { role: removingNode?.role ?? "" })}
        description={t("agents.team.removeDescription")}
        confirmLabel={t("agents.team.remove")}
        onConfirm={async () => {
          if (!removingNode) return;
          await deleteNode.mutateAsync(removingNode.id);
          setRemovingNode(null);
          updateSearch({ agent: undefined });
        }}
      />
    </>
  );
}
