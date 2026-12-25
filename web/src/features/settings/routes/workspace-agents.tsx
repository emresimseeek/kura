import { Link, useNavigate } from "@tanstack/react-router";
import { Bot, CircleStop, FolderOpen, Pencil, Play, Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import { useMembers, useWorkspaceAccess, useWorkspaceAgents } from "@/api/members";
import { useProjects } from "@/api/projects";
import { useRunners } from "@/api/runners";
import type { MemberUser, WorkspaceAgent } from "@/api/types";
import { ProgramLogo } from "@/components/agent-programs";
import { EmptyState } from "@/components/empty-state";
import { RowMenu } from "@/components/row-menu";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { programDisplayName } from "@/features/agents/status";
import { WorkspaceUsage } from "@/features/planning/usage-report";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { personName } from "@/lib/person";
import { cn } from "@/lib/utils";
import { EditAgentForm } from "../components/agent-form";
import { type Removal, RemoveAgentDialog, removalOf } from "../components/agent-names";
import { PauseDialog, ResumeDialog } from "../components/agent-pause";
import { Modal } from "../components/form";
import { Loaded } from "../components/layout";
import { SettingsPage } from "../settings-page";
import { AgentsSkeleton } from "../skeletons";

const gridCols =
  "grid-cols-[minmax(0,1.1fr)_minmax(0,1.5fr)_minmax(0,0.8fr)_minmax(0,1fr)_minmax(0,1.3fr)_2rem]";

function nowInfo(agent: WorkspaceAgent): { dot: string; label: string } {
  switch (agent.now.kind) {
    case "working":
      return {
        dot: "bg-[var(--tag-green)]",
        label: agent.now.issue_key
          ? t("settings.agents.now.workingOn", { issue: agent.now.issue_key })
          : t("settings.agents.now.working"),
      };
    case "waiting":
      return {
        dot: "bg-[var(--tag-amber)]",
        label: agent.now.issue_key
          ? t("settings.agents.now.waitingOn", { issue: agent.now.issue_key })
          : t("settings.agents.now.waiting"),
      };
    case "ready":
      return { dot: "bg-muted-foreground/60", label: t("settings.agents.now.ready") };
    case "away":
      return { dot: "bg-muted-foreground/60", label: t("settings.agents.now.away") };
    case "paused":
      return { dot: "bg-muted-foreground/60", label: t("settings.agents.now.paused") };
    case "disabled":
      return { dot: "bg-muted-foreground/60", label: t("settings.agents.now.disabled") };
    case "no_runner":
      return { dot: "bg-muted-foreground/60", label: t("settings.agents.now.noRunner") };
  }
}

function worksWithText(agent: WorkspaceAgent): string {
  const prog = agent.program ? programDisplayName(agent.program) : "";
  if (!prog) return "—";
  const model = agent.model.trim() || t("settings.agents.defaultModel");
  return `${prog}, ${model}`;
}

export default function WorkspaceAgentsRoute() {
  const workspace = useWorkspace();
  const navigate = useNavigate();
  const agentsQuery = useWorkspaceAgents(workspace.id);
  const membersQuery = useMembers(workspace.id);
  const runnersQuery = useRunners();
  const projectsQuery = useProjects(workspace.id);
  const access = useWorkspaceAccess(workspace);

  const [editing, setEditing] = useState<MemberUser | null>(null);
  const [removing, setRemoving] = useState<Removal | null>(null);
  const [pausing, setPausing] = useState<MemberUser | null>(null);
  const [resuming, setResuming] = useState<MemberUser | null>(null);

  const members = membersQuery.data ?? [];
  const runners = runnersQuery.data ?? [];
  const projects = projectsQuery.data ?? [];
  const hasRunner = runners.length > 0;
  const memberUser = (id: string) => members.find((item) => item.user.id === id)?.user;

  const newAgentButton = access.writeShared ? (
    !runnersQuery.isPending && !hasRunner ? (
      <Button asChild>
        <Link to="/settings/runners">
          <Plus aria-hidden="true" className="bar-icon" />
          {t("settings.agents.new")}
        </Link>
      </Button>
    ) : projects.length === 1 && projects[0] ? (
      <Button asChild>
        <Link
          to="/w/$slug/p/$projectKey/agents"
          params={{ slug: workspace.slug, projectKey: projects[0].key }}
        >
          <Plus aria-hidden="true" className="bar-icon" />
          {t("settings.agents.new")}
        </Link>
      </Button>
    ) : projects.length > 1 ? (
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button>
            <Plus aria-hidden="true" className="bar-icon" />
            {t("settings.agents.new")}
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="min-w-44">
          {projects.map((project) => (
            <DropdownMenuItem
              key={project.id}
              onSelect={() =>
                void navigate({
                  to: "/w/$slug/p/$projectKey/agents",
                  params: { slug: workspace.slug, projectKey: project.key },
                })
              }
            >
              {project.name}
            </DropdownMenuItem>
          ))}
        </DropdownMenuContent>
      </DropdownMenu>
    ) : (
      <Button disabled title={t("settings.agents.noProjects")}>
        <Plus aria-hidden="true" className="bar-icon" />
        {t("settings.agents.new")}
      </Button>
    )
  ) : undefined;

  const openProject = (projectKey: string, agentId: string) => {
    void navigate({
      to: "/w/$slug/p/$projectKey/agents",
      params: { slug: workspace.slug, projectKey },
      search: { view: "list", agent: agentId },
    });
  };

  return (
    <SettingsPage title={t("settings.page.agents")} actions={newAgentButton}>
      <Loaded query={agentsQuery} skeleton={<AgentsSkeleton />}>
        {(agents) => {
          if (agents.length === 0) {
            return (
              <EmptyState
                icon={Bot}
                title={t("settings.agents.empty")}
                description={t("settings.agents.emptyHint")}
                action={
                  access.writeShared &&
                  (!runnersQuery.isPending && !hasRunner ? (
                    <Button variant="outline" asChild>
                      <Link to="/settings/runners">{t("agents.empty.runner.action")}</Link>
                    </Button>
                  ) : projects.length === 1 && projects[0] ? (
                    <Button variant="outline" asChild>
                      <Link
                        to="/w/$slug/p/$projectKey/agents"
                        params={{ slug: workspace.slug, projectKey: projects[0].key }}
                      >
                        {t("settings.agents.new")}
                      </Link>
                    </Button>
                  ) : null)
                }
              />
            );
          }
          return (
            <div className="@container min-w-0">
              <table
                aria-label={t("settings.page.agents")}
                className="block w-full min-w-0 text-sm"
              >
                <thead className="block @max-xl:hidden">
                  <tr
                    className={cn(
                      "grid h-9 items-center gap-x-4 border-b text-left text-[13px] text-muted-foreground",
                      gridCols,
                    )}
                  >
                    <th scope="col" className="font-normal">
                      {t("settings.agents.col.agent")}
                    </th>
                    <th scope="col" className="font-normal">
                      {t("settings.agents.col.worksWith")}
                    </th>
                    <th scope="col" className="font-normal">
                      {t("settings.agents.col.runner")}
                    </th>
                    <th scope="col" className="font-normal">
                      {t("settings.agents.col.projects")}
                    </th>
                    <th scope="col" className="font-normal">
                      {t("settings.agents.col.now")}
                    </th>
                    <th scope="col" className="font-normal" />
                  </tr>
                </thead>
                <tbody className="block divide-y border-b">
                  {agents.map((agent) => {
                    const user = memberUser(agent.id);
                    const canManage = agent.own || access.manage;
                    const showMenu = agent.projects.length > 0 || (canManage && user !== undefined);
                    const worksWith = worksWithText(agent);
                    const runner = agent.own ? agent.runner_name || "—" : "—";
                    const projectNames =
                      agent.projects.length > 0
                        ? agent.projects.map((p) => p.name).join(", ")
                        : "—";
                    const now = nowInfo(agent);
                    const display = agent.own
                      ? agent.name
                      : personName({
                          kind: "agent",
                          name: agent.name,
                          owner_name: agent.owner_name,
                        });
                    const secondaryLine = [
                      worksWith !== "—" ? worksWith : "",
                      agent.own && agent.runner_name ? agent.runner_name : "",
                      agent.projects.length > 0 ? agent.projects.map((p) => p.name).join(", ") : "",
                    ]
                      .filter(Boolean)
                      .join(" · ");
                    return (
                      <tr
                        key={agent.id}
                        className={cn(
                          "min-h-14 items-center @xl:grid @xl:gap-x-4 @max-xl:flex @max-xl:flex-col @max-xl:items-stretch @max-xl:justify-center @max-xl:gap-0.5 @max-xl:py-3",
                          gridCols,
                        )}
                      >
                        {/* Wide desktop cells */}
                        <td className="flex min-w-0 items-center gap-3 @max-xl:hidden">
                          {agent.program ? (
                            <ProgramLogo program={agent.program} className="size-[18px]" />
                          ) : (
                            <Bot
                              aria-hidden="true"
                              className="size-[18px] shrink-0 text-muted-foreground"
                            />
                          )}
                          <span className="truncate font-medium text-foreground">{agent.name}</span>
                          {!agent.own && agent.owner_name && (
                            <span className="truncate text-muted-foreground text-xs">
                              {agent.owner_name}
                            </span>
                          )}
                        </td>
                        <td
                          className="truncate text-muted-foreground @max-xl:hidden"
                          title={
                            agent.own && agent.fallback_program
                              ? `${worksWith} / ${programDisplayName(agent.fallback_program)}`
                              : worksWith
                          }
                        >
                          {worksWith}
                        </td>
                        <td className="truncate text-muted-foreground @max-xl:hidden">{runner}</td>
                        <td className="truncate text-muted-foreground @max-xl:hidden">
                          {projectNames}
                        </td>
                        <td className="flex min-w-0 items-center gap-2 text-foreground @max-xl:hidden">
                          <span
                            aria-hidden="true"
                            className={cn("size-[7px] shrink-0 rounded-full", now.dot)}
                          />
                          <span className="truncate">{now.label}</span>
                        </td>
                        <td className="flex justify-end @max-xl:hidden">
                          {showMenu && (
                            <RowMenu
                              label={t("common.actionsFor", { name: display })}
                              className="pull-end"
                            >
                              {agent.projects.length === 1 && agent.projects[0] && (
                                <DropdownMenuItem
                                  onSelect={() =>
                                    openProject(agent.projects[0]?.key ?? "", agent.id)
                                  }
                                >
                                  <FolderOpen aria-hidden="true" />
                                  {t("settings.agents.openInProject")}
                                </DropdownMenuItem>
                              )}
                              {agent.projects.length > 1 && (
                                <DropdownMenuSub>
                                  <DropdownMenuSubTrigger>
                                    <FolderOpen aria-hidden="true" />
                                    {t("settings.agents.openInProject")}
                                  </DropdownMenuSubTrigger>
                                  <DropdownMenuSubContent>
                                    {agent.projects.map((p) => (
                                      <DropdownMenuItem
                                        key={p.id}
                                        onSelect={() => openProject(p.key, agent.id)}
                                      >
                                        {p.name}
                                      </DropdownMenuItem>
                                    ))}
                                  </DropdownMenuSubContent>
                                </DropdownMenuSub>
                              )}
                              {agent.own && user && (
                                <>
                                  {agent.projects.length > 0 && <DropdownMenuSeparator />}
                                  <DropdownMenuItem onSelect={() => setEditing(user)}>
                                    <Pencil aria-hidden="true" />
                                    {t("settings.rename")}
                                  </DropdownMenuItem>
                                  {user.paused_at === null ? (
                                    <DropdownMenuItem onSelect={() => setPausing(user)}>
                                      <CircleStop aria-hidden="true" />
                                      {t("settings.agents.pause")}
                                    </DropdownMenuItem>
                                  ) : (
                                    <DropdownMenuItem onSelect={() => setResuming(user)}>
                                      <Play aria-hidden="true" />
                                      {t("settings.agents.resume")}
                                    </DropdownMenuItem>
                                  )}
                                </>
                              )}
                              {canManage && user && (
                                <>
                                  {(agent.own || agent.projects.length > 0) && (
                                    <DropdownMenuSeparator />
                                  )}
                                  <DropdownMenuItem
                                    variant="destructive"
                                    onSelect={() => setRemoving(removalOf(user, members))}
                                  >
                                    <Trash2 aria-hidden="true" />
                                    {t("common.delete")}
                                  </DropdownMenuItem>
                                </>
                              )}
                            </RowMenu>
                          )}
                        </td>

                        {/* Phone two-line layout */}
                        <td className="hidden min-w-0 flex-col gap-0.5 @max-xl:flex">
                          <div className="flex min-w-0 items-center gap-2.5">
                            {agent.program ? (
                              <ProgramLogo program={agent.program} className="size-[18px]" />
                            ) : (
                              <Bot
                                aria-hidden="true"
                                className="size-[18px] shrink-0 text-muted-foreground"
                              />
                            )}
                            <span className="min-w-0 flex-1 truncate font-medium text-foreground">
                              {agent.name}
                              {!agent.own && agent.owner_name && (
                                <span className="ml-1.5 font-normal text-muted-foreground text-xs">
                                  {agent.owner_name}
                                </span>
                              )}
                            </span>
                            <span className="flex shrink-0 items-center gap-1.5 text-foreground text-xs">
                              <span
                                aria-hidden="true"
                                className={cn("size-[7px] shrink-0 rounded-full", now.dot)}
                              />
                              <span className="max-w-28 truncate">{now.label}</span>
                            </span>
                            {showMenu && (
                              <RowMenu
                                label={t("common.actionsFor", { name: display })}
                                className="pull-end shrink-0"
                              >
                                {agent.projects.length === 1 && agent.projects[0] && (
                                  <DropdownMenuItem
                                    onSelect={() =>
                                      openProject(agent.projects[0]?.key ?? "", agent.id)
                                    }
                                  >
                                    <FolderOpen aria-hidden="true" />
                                    {t("settings.agents.openInProject")}
                                  </DropdownMenuItem>
                                )}
                                {agent.projects.length > 1 && (
                                  <DropdownMenuSub>
                                    <DropdownMenuSubTrigger>
                                      <FolderOpen aria-hidden="true" />
                                      {t("settings.agents.openInProject")}
                                    </DropdownMenuSubTrigger>
                                    <DropdownMenuSubContent>
                                      {agent.projects.map((p) => (
                                        <DropdownMenuItem
                                          key={p.id}
                                          onSelect={() => openProject(p.key, agent.id)}
                                        >
                                          {p.name}
                                        </DropdownMenuItem>
                                      ))}
                                    </DropdownMenuSubContent>
                                  </DropdownMenuSub>
                                )}
                                {agent.own && user && (
                                  <>
                                    {agent.projects.length > 0 && <DropdownMenuSeparator />}
                                    <DropdownMenuItem onSelect={() => setEditing(user)}>
                                      <Pencil aria-hidden="true" />
                                      {t("settings.rename")}
                                    </DropdownMenuItem>
                                    {user.paused_at === null ? (
                                      <DropdownMenuItem onSelect={() => setPausing(user)}>
                                        <CircleStop aria-hidden="true" />
                                        {t("settings.agents.pause")}
                                      </DropdownMenuItem>
                                    ) : (
                                      <DropdownMenuItem onSelect={() => setResuming(user)}>
                                        <Play aria-hidden="true" />
                                        {t("settings.agents.resume")}
                                      </DropdownMenuItem>
                                    )}
                                  </>
                                )}
                                {canManage && user && (
                                  <>
                                    {(agent.own || agent.projects.length > 0) && (
                                      <DropdownMenuSeparator />
                                    )}
                                    <DropdownMenuItem
                                      variant="destructive"
                                      onSelect={() => setRemoving(removalOf(user, members))}
                                    >
                                      <Trash2 aria-hidden="true" />
                                      {t("common.delete")}
                                    </DropdownMenuItem>
                                  </>
                                )}
                              </RowMenu>
                            )}
                          </div>
                          {secondaryLine && (
                            <div className="truncate pl-[28px] text-muted-foreground text-xs">
                              {secondaryLine}
                            </div>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          );
        }}
      </Loaded>
      <WorkspaceUsage workspaceId={workspace.id} />
      <Modal
        open={editing !== null}
        onOpenChange={() => setEditing(null)}
        title={t("settings.editItem", { name: editing?.name ?? "" })}
      >
        {editing && <EditAgentForm agent={editing} onDone={() => setEditing(null)} />}
      </Modal>
      <RemoveAgentDialog
        workspaceId={workspace.id}
        removal={removing}
        onClose={() => setRemoving(null)}
      />
      <PauseDialog agent={pausing} members={members} onClose={() => setPausing(null)} />
      <ResumeDialog agent={resuming} members={members} onClose={() => setResuming(null)} />
    </SettingsPage>
  );
}
