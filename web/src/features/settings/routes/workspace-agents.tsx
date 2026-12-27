import { useQuery } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { Bot, CircleStop, FolderOpen, Pencil, Play, Plug, Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import {
  useWorkspaceAccess,
  useWorkspaceAgents,
  membersQuery as workspaceMembersQuery,
} from "@/api/members";
import { useProjects } from "@/api/projects";
import { useRunners } from "@/api/runners";
import type { Member, MemberUser, ProgramReach, WorkspaceAgent } from "@/api/types";
import { findAgentProgram, ProgramLogo } from "@/components/agent-programs";
import { EmptyState } from "@/components/empty-state";
import { Section } from "@/components/layout";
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
import { formatDateTime, formatRelative } from "@/lib/format";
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
const connectedGridCols =
  "grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)_minmax(0,1.2fr)_minmax(0,1fr)_minmax(0,0.9fr)]";
// Open wake sessions expire after 60 seconds, so refresh reach twice as often while visible.
export const membersRefreshMs = 30_000;

function reachInfo(conn: ProgramReach | null): { dot: string; label: string } {
  if (!conn) return { dot: "bg-muted-foreground/60", label: t("settings.agents.reach.none") };
  switch (conn.reach) {
    case "listening":
      return { dot: "bg-[var(--tag-green)]", label: t("settings.agents.reach.listening") };
    case "asleep":
      return { dot: "bg-[var(--tag-amber)]", label: t("settings.agents.reach.asleep") };
    case "no_hook":
      return { dot: "bg-muted-foreground/60", label: t("settings.agents.reach.noHook") };
  }
}

function lastActiveText(timestamp: number | undefined): string {
  if (timestamp === undefined) return t("settings.programs.never");
  if (Math.abs(Date.now() - timestamp) < 60_000) return t("settings.programs.now");
  return formatRelative(timestamp);
}

function connProgramLabel(conn: ProgramReach | null): string {
  if (!conn) return "—";
  if (conn.name) return conn.name;
  if (conn.program) return programDisplayName(conn.program);
  return "—";
}

function ConnectedProgramIcon({ program }: { program?: string }) {
  return findAgentProgram(program) ? (
    <ProgramLogo program={program ?? ""} className="size-[18px]" />
  ) : (
    <Plug aria-hidden="true" className="size-[18px] shrink-0 text-muted-foreground" />
  );
}

function ConnectedAgentsTable({ members }: { members: Member[] }) {
  return (
    <div className="@container min-w-0">
      <table aria-label={t("settings.agents.connected")} className="block w-full min-w-0 text-sm">
        <thead className="block @max-xl:hidden">
          <tr
            className={cn(
              "grid h-9 items-center gap-x-4 border-b text-left text-[13px] text-muted-foreground",
              connectedGridCols,
            )}
          >
            <th scope="col" className="font-normal">
              {t("settings.agents.col.agent")}
            </th>
            <th scope="col" className="font-normal">
              {t("settings.programs.col.owner")}
            </th>
            <th scope="col" className="font-normal">
              {t("settings.programs.col.program")}
            </th>
            <th scope="col" className="font-normal">
              {t("settings.agents.col.lastActive")}
            </th>
            <th scope="col" className="font-normal">
              {t("settings.agents.col.reach")}
            </th>
          </tr>
        </thead>
        <tbody className="block">
          {members.map((member) => {
            const rows: (ProgramReach | null)[] =
              member.connections && member.connections.length > 0 ? member.connections : [null];
            const stateNote =
              member.user.disabled_at !== null
                ? t("settings.agents.now.disabled")
                : member.user.paused_at !== null
                  ? t("settings.agents.now.paused")
                  : "";
            return rows.map((conn, index) => {
              const isFirst = index === 0;
              const isLast = index === rows.length - 1;
              const reach = reachInfo(conn);
              const program = connProgramLabel(conn);
              const lastActive = lastActiveText(conn?.last_used_at);
              const owner = member.user.owner_name || "—";
              const iconProgram = conn?.program ?? member.user.program ?? undefined;
              const secondaryLine = (
                isFirst
                  ? [program !== "—" ? program : "", conn ? lastActive : "", stateNote]
                  : [conn ? lastActive : ""]
              )
                .filter(Boolean)
                .join(" · ");
              const rowKey = conn
                ? `${member.user.id}:${conn.program ?? ""}:${conn.name ?? ""}:${index}`
                : member.user.id;
              return (
                <tr
                  key={rowKey}
                  className={cn(
                    "min-h-12 items-center @xl:grid @xl:gap-x-4 @xl:py-2 @max-xl:flex @max-xl:flex-col @max-xl:items-stretch @max-xl:justify-center @max-xl:gap-0.5",
                    isFirst ? "@max-xl:pt-3" : "@max-xl:pt-1",
                    isLast ? "border-b @max-xl:pb-3" : "@max-xl:pb-1",
                    connectedGridCols,
                  )}
                >
                  {/* Wide desktop cells */}
                  <td className="flex min-w-0 items-center gap-3 @max-xl:hidden">
                    {isFirst && (
                      <>
                        <ConnectedProgramIcon program={iconProgram} />
                        <span className="truncate font-medium text-foreground">
                          {member.user.name}
                        </span>
                        {stateNote && (
                          <span className="shrink-0 text-muted-foreground text-xs">
                            {stateNote}
                          </span>
                        )}
                      </>
                    )}
                  </td>
                  <td className="truncate text-muted-foreground @max-xl:hidden">
                    {isFirst ? owner : ""}
                  </td>
                  <td className="flex min-w-0 items-center gap-2 text-muted-foreground @max-xl:hidden">
                    {conn && <ConnectedProgramIcon program={conn.program} />}
                    <span className="truncate">{program}</span>
                  </td>
                  <td
                    className="truncate text-muted-foreground tabular-nums @max-xl:hidden"
                    title={
                      conn?.last_used_at !== undefined
                        ? formatDateTime(conn.last_used_at)
                        : undefined
                    }
                  >
                    {conn ? lastActive : "—"}
                  </td>
                  <td className="flex min-w-0 items-center gap-2 text-foreground @max-xl:hidden">
                    <span
                      aria-hidden="true"
                      className={cn("size-[7px] shrink-0 rounded-full", reach.dot)}
                    />
                    <span className="truncate">{reach.label}</span>
                  </td>

                  {/* Phone two-line layout */}
                  <td className="hidden min-w-0 flex-col gap-0.5 @max-xl:flex">
                    <div className="flex min-w-0 items-center gap-2.5">
                      {isFirst ? (
                        <ConnectedProgramIcon program={iconProgram} />
                      ) : (
                        <span aria-hidden="true" className="size-[18px] shrink-0" />
                      )}
                      <span className="min-w-0 flex-1 truncate">
                        {isFirst ? (
                          <>
                            <span className="font-medium text-foreground">{member.user.name}</span>
                            {member.user.owner_name && (
                              <span className="ml-1.5 font-normal text-muted-foreground text-xs">
                                {member.user.owner_name}
                              </span>
                            )}
                          </>
                        ) : (
                          <span className="text-foreground">{program}</span>
                        )}
                      </span>
                      <span className="flex shrink-0 items-center gap-1.5 whitespace-nowrap text-foreground text-xs">
                        <span
                          aria-hidden="true"
                          className={cn("size-[7px] shrink-0 rounded-full", reach.dot)}
                        />
                        <span>{reach.label}</span>
                      </span>
                    </div>
                    {secondaryLine && (
                      <div className="truncate pl-[28px] text-muted-foreground text-xs tabular-nums">
                        {secondaryLine}
                      </div>
                    )}
                  </td>
                </tr>
              );
            });
          })}
        </tbody>
      </table>
    </div>
  );
}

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
  const membersQuery = useQuery({
    ...workspaceMembersQuery(workspace.id),
    refetchOnMount: "always",
    refetchInterval: membersRefreshMs,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: "always",
  });
  const runnersQuery = useRunners();
  const projectsQuery = useProjects(workspace.id);
  const access = useWorkspaceAccess(workspace);

  const [editing, setEditing] = useState<MemberUser | null>(null);
  const [removing, setRemoving] = useState<Removal | null>(null);
  const [pausing, setPausing] = useState<MemberUser | null>(null);
  const [resuming, setResuming] = useState<MemberUser | null>(null);

  const members = membersQuery.data ?? [];
  const programAgents = members.filter(
    (member) =>
      member.user.kind === "agent" &&
      member.user.program_of === null &&
      member.user.agent_type !== "runner",
  );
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
      search: { agent: agentId },
    });
  };

  return (
    <SettingsPage title={t("settings.page.agents")} actions={newAgentButton}>
      <Loaded query={agentsQuery} skeleton={<AgentsSkeleton />}>
        {(agents) => {
          if (agents.length === 0 && membersQuery.isPending) {
            return <AgentsSkeleton />;
          }
          if (agents.length === 0 && programAgents.length === 0) {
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
          const runnerTable = agents.length > 0 && (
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
          if (agents.length === 0) {
            return (
              <Section title={t("settings.agents.connected")}>
                <ConnectedAgentsTable members={programAgents} />
              </Section>
            );
          }
          if (programAgents.length === 0) {
            return runnerTable;
          }
          return (
            <div className="grid min-w-0 grid-cols-1 gap-8">
              <Section title={t("settings.agents.runner")}>{runnerTable}</Section>
              <Section title={t("settings.agents.connected")}>
                <ConnectedAgentsTable members={programAgents} />
              </Section>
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
