import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { Bot, ChevronLeft, GitFork, Plus, Trash2 } from "lucide-react";
import { useMemo, useState } from "react";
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
import type { AgentJob, TeamNode } from "@/api/types";
import { Choice } from "@/components/choice";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { RowMenu } from "@/components/row-menu";
import { Button } from "@/components/ui/button";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import { TopBar, useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatCompact } from "@/lib/format";
import { cn } from "@/lib/utils";
import { AddAgentMenu } from "../add-agent-menu";
import { BrainView } from "../brain-view";
import { TeamCanvas } from "../canvas";
import { agentFieldPermissions, flattenTree } from "../logic";
import { RunView } from "../run-view";
import type { AgentsSearch, AgentTab } from "../search";
import { AgentSettingsView } from "../settings-view";
import { AgentsScreenSkeleton } from "../skeletons";
import { type AgentLiveStatus, deriveAgentStatus, programDisplayName } from "../status";
import { TalkView } from "../talk-view";
import { TeamList } from "../team-list";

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

  const teams = teamsQuery.data ?? [];
  const otherTeams = teams.filter((team) => team.user_id !== account.id);
  const nodes = teamQuery.data ?? [];
  const members = membersQuery.data ?? [];
  const talks = isOtherTeam ? [] : (talksQuery.data ?? []);
  const issues = issuesQuery.data?.items ?? [];
  const proposals = isOtherTeam ? [] : (proposalsQuery.data ?? []);
  const runners = runnersQuery.data ?? [];

  const flatNodes = useMemo(() => flattenTree(nodes), [nodes]);
  const selectedNode = useMemo(() => {
    if (search.agent) {
      const byId = nodes.find((n) => n.id === search.agent || n.agent_id === search.agent);
      if (byId) return byId;
    }
    return flatNodes[0]?.node ?? null;
  }, [flatNodes, nodes, search.agent]);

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

  const tab: AgentTab = isOtherTeam ? "runs" : (search.tab ?? "talk");
  // Canvas is the default desktop view (talk on own team, read-only tree on another person's team).
  const showCanvas = isOtherTeam
    ? search.view !== "list"
    : tab === "talk" && search.view !== "list";
  const mobilePaneOpen = Boolean(search.agent && search.view === "list");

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

  const updateSearch = (patch: Partial<AgentsSearch>) => {
    void navigate({
      to: "/w/$slug/p/$projectKey/agents",
      params: { slug: workspace.slug, projectKey: project.key },
      search: {
        view: search.view,
        agent: search.agent,
        tab: search.tab,
        job: search.job,
        note: search.note,
        of: search.of,
        ...patch,
      },
      replace: true,
    });
  };

  const selectNode = (node: TeamNode, nextTab: AgentTab = tab, view?: "canvas" | "list") => {
    updateSearch({
      agent: node.agent_id,
      tab: nextTab,
      view,
      job: nextTab === "runs" ? search.job : undefined,
      note: nextTab === "brain" ? search.note : undefined,
    });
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
          updateSearch({
            of: nextOther ? next : undefined,
            agent: undefined,
            job: undefined,
            note: undefined,
            tab: nextOther ? "runs" : "talk",
            view: undefined,
          });
        }}
        className="h-7 min-w-0 max-w-44 shrink border-transparent bg-transparent text-muted-foreground shadow-none hover:bg-muted/60 hover:text-foreground data-[size=sm]:h-7 max-sm:max-w-[132px] dark:bg-transparent dark:hover:bg-muted/60"
      />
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
  if (nodes.length === 0) {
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
    const renderEmptyAdd = (trigger: React.ReactElement) => (
      <AddAgentMenu
        workspaceSlug={workspace.slug}
        projectKey={project.key}
        projectId={project.id}
        accountId={account.id}
        runners={runners}
        nodes={nodes}
        members={members}
        align="end"
        onAdded={(node) => selectNode(node, "talk", "canvas")}
      >
        {trigger}
      </AddAgentMenu>
    );
    return (
      <>
        <TopBar
          title={t("agents.title")}
          beside={teamSelect}
          actions={
            canEditOwnTeam
              ? renderEmptyAdd(
                  <Button
                    size="sm"
                    aria-label={t("agents.addAgent")}
                    className="shrink-0 max-sm:w-8 max-sm:px-0"
                  >
                    <Plus aria-hidden="true" />
                    <span className="max-sm:hidden">{t("agents.addAgent")}</span>
                  </Button>,
                )
              : undefined
          }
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
                    onAdded={(node) => selectNode(node, "talk", "canvas")}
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

  return (
    <>
      <TopBar
        title={t("agents.title")}
        beside={teamSelect}
        actions={
          showCanvas ? (
            <div className="flex items-center gap-3">
              {summaryParts.length > 0 && (
                <span className="text-muted-foreground text-[13px] tabular-nums max-sm:hidden">
                  {summaryParts.join(", ")}
                </span>
              )}
              {canEditOwnTeam && (
                <AddAgentMenu
                  workspaceSlug={workspace.slug}
                  projectKey={project.key}
                  projectId={project.id}
                  accountId={account.id}
                  runners={runners}
                  nodes={nodes}
                  members={members}
                  align="end"
                  onAdded={(node) => selectNode(node, "talk", "canvas")}
                >
                  <Button
                    variant="outline"
                    size="sm"
                    aria-label={t("agents.addAgent")}
                    className="shrink-0 max-sm:w-8 max-sm:px-0"
                  >
                    <Plus aria-hidden="true" />
                    <span className="max-sm:hidden">{t("agents.addAgent")}</span>
                  </Button>
                </AddAgentMenu>
              )}
            </div>
          ) : undefined
        }
      />

      {showCanvas ? (
        <>
          <div className="flex min-h-0 flex-1 flex-col max-md:hidden">
            <TeamCanvas
              workspaceId={workspace.id}
              projectId={project.id}
              nodes={nodes}
              statuses={statuses}
              talkJobs={talkJobs}
              selectedNode={selectedNode}
              onSelectNode={(node) => selectNode(node, isOtherTeam ? "runs" : "talk", "canvas")}
              onExpandTalk={() =>
                updateSearch({ view: "list", tab: isOtherTeam ? "runs" : "talk" })
              }
              onOpenRun={(jobId) => updateSearch({ tab: "runs", job: jobId, view: "list" })}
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
                  onAdded={(created) => selectNode(created, "talk", "canvas")}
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
              canWrite={canWrite && !isOtherTeam}
              readOnly={isOtherTeam}
              onRemoveNode={
                canManage && isOtherTeam && project.archived_at === null
                  ? (node) => setRemovingNode(node)
                  : undefined
              }
              proposals={proposals}
            />
          </div>
          <TeamList
            nodes={nodes}
            statuses={statuses}
            selectedId={selectedNode?.id ?? null}
            onSelect={(node) => selectNode(node, isOtherTeam ? "runs" : "talk", "list")}
            canManage={false}
            className="min-h-0 flex-1 border-r-0 md:hidden"
          />
        </>
      ) : (
        <div className="flex min-h-0 flex-1">
          <TeamList
            nodes={nodes}
            statuses={statuses}
            selectedId={selectedNode?.id ?? null}
            onSelect={(node) => selectNode(node, tab, "list")}
            canManage={canEditOwnTeam}
            addControl={
              <AddAgentMenu
                workspaceSlug={workspace.slug}
                projectKey={project.key}
                projectId={project.id}
                accountId={account.id}
                runners={runners}
                nodes={nodes}
                members={members}
                align="end"
                onAdded={(node) => selectNode(node, "talk", "list")}
              >
                <IconButton
                  label={t("agents.addAgent")}
                  className="text-muted-foreground hover:text-foreground"
                >
                  <Plus aria-hidden="true" />
                </IconButton>
              </AddAgentMenu>
            }
            onShowCanvas={() =>
              updateSearch({ view: "canvas", tab: isOtherTeam ? "runs" : "talk" })
            }
            className={cn(
              "w-[272px] shrink-0 max-md:w-full max-md:border-r-0",
              mobilePaneOpen && "max-md:hidden",
            )}
          />

          <div className={cn("flex min-w-0 flex-1 flex-col", !mobilePaneOpen && "max-md:hidden")}>
            {selectedNode && perms ? (
              <>
                <header className="flex h-[52px] shrink-0 items-center gap-1 border-b pr-3.5 pl-6 max-md:h-14 max-md:px-2">
                  <IconButton
                    label={t("agents.team.backToList")}
                    onClick={() => updateSearch({ agent: undefined, view: "list" })}
                    className="md:hidden"
                  >
                    <ChevronLeft aria-hidden="true" />
                  </IconButton>
                  <div className="flex min-w-0 flex-1 items-baseline gap-2">
                    <span className="truncate font-semibold text-sm">{selectedNode.role}</span>
                    <span className="truncate text-muted-foreground text-[13px] max-sm:hidden">
                      {programDisplayName(
                        statuses.get(selectedNode.agent_id)?.job?.program ||
                          selectedNode.effective_program,
                      )}
                    </span>
                  </div>
                  <IconButton
                    label={t("agents.talk.showCanvas")}
                    onClick={() =>
                      updateSearch({ view: "canvas", tab: isOtherTeam ? "runs" : "talk" })
                    }
                    className="mr-1 text-muted-foreground md:hidden"
                  >
                    <GitFork aria-hidden="true" />
                  </IconButton>
                  {isOtherTeam && canManage && project.archived_at === null && (
                    <RowMenu
                      label={t("common.actionsFor", { name: selectedNode.role })}
                      className="shrink-0"
                    >
                      <DropdownMenuItem
                        variant="destructive"
                        onSelect={() => setRemovingNode(selectedNode)}
                      >
                        <Trash2 aria-hidden="true" />
                        {t("agents.team.removeFromProject")}
                      </DropdownMenuItem>
                    </RowMenu>
                  )}
                  {!isOtherTeam && (
                    <nav aria-label={t("agents.title")} className="flex items-center gap-1">
                      {(["talk", "runs", "brain", "settings"] as const).map((item) => (
                        <button
                          key={item}
                          type="button"
                          aria-current={tab === item ? "page" : undefined}
                          onClick={() => updateSearch({ tab: item, view: "list" })}
                          className={cn(
                            "h-8 rounded-lg px-2.5 text-[13px] transition-colors max-md:h-9 max-md:px-2",
                            tab === item
                              ? "bg-muted font-medium text-foreground"
                              : "text-muted-foreground hover:text-foreground",
                          )}
                        >
                          {t(`agents.tab.${item}`)}
                        </button>
                      ))}
                    </nav>
                  )}
                </header>

                {tab === "talk" && !isOtherTeam && (
                  <TalkView
                    workspaceId={workspace.id}
                    projectId={project.id}
                    node={selectedNode}
                    talkJob={talkJobs.get(selectedNode.agent_id) ?? null}
                    canWrite={canWrite}
                    canManage={canManage}
                    proposals={proposals}
                    onOpenRun={(jobId) => updateSearch({ tab: "runs", job: jobId, view: "list" })}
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
                    onSelectJob={(jobId) => updateSearch({ job: jobId, tab: "runs", view: "list" })}
                    issues={issues}
                    talkJob={
                      isOtherTeam
                        ? null
                        : (talks.find((item) => item.agent_id === selectedNode.agent_id)?.job ??
                          null)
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
            )}
          </div>
        </div>
      )}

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
