import { Link } from "@tanstack/react-router";
import { Pencil, Plug, Plus, Shield, Trash2, Unplug } from "lucide-react";
import { useState } from "react";
import { useRevokeApiKey, useUpdateApiKey } from "@/api/account";
import { useMembers, useWorkspaceAccess, useWorkspaceConnections } from "@/api/members";
import { useProjects } from "@/api/projects";
import type { ApiKey, Connection, ConnectionKey, MemberUser, Project } from "@/api/types";
import { ProgramLogo } from "@/components/agent-programs";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { EmptyState } from "@/components/empty-state";
import { Section } from "@/components/layout";
import { RowMenu } from "@/components/row-menu";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { DropdownMenuItem, DropdownMenuSeparator } from "@/components/ui/dropdown-menu";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatDateTime, formatDay, formatRelative, toDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { EditAgentForm } from "../components/agent-form";
import { type Removal, RemoveAgentDialog, removalOf } from "../components/agent-names";
import { Form, Modal } from "../components/form";
import { EditKeyDialog } from "../components/key-form";
import { keyKindLabel, revokeHintText } from "../components/key-parts";
import { Loaded } from "../components/layout";
import { SettingsPage } from "../settings-page";
import { ConnectedProgramsSkeleton } from "../skeletons";

const gridCols =
  "grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_2rem]";
const othersGridCols = "grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)_minmax(0,1fr)]";

function rightsText(key: ConnectionKey): string {
  if (key.scopes.includes("delete")) return t("settings.programs.rights.delete");
  if (key.scopes.includes("write")) return t("settings.programs.rights.write");
  return t("settings.programs.rights.read");
}

function projectsText(key: ConnectionKey, projects: Project[]): string {
  if (!key.limited) return t("settings.keys.allProjects");
  if (key.project_ids.length === 0) return t("settings.keys.noProjects");
  const names = key.project_ids.flatMap(
    (id) => projects.find((project) => project.id === id)?.name ?? [],
  );
  const rest = key.project_ids.length - names.length;
  return [...names, ...(rest > 0 ? [t("keys.moreProjects", { count: rest })] : [])].join(", ");
}

function lastUsedText(timestamp: number | null): string {
  if (timestamp === null) return t("settings.programs.never");
  if (Math.abs(Date.now() - timestamp) < 60_000) return t("settings.programs.now");
  return formatRelative(timestamp);
}

function toApiKey(row: Connection): ApiKey | null {
  if (!row.key) return null;
  return {
    ...row.key,
    user_id: row.agent_id,
    revoked_at: null,
    last_used_ip: "",
    last_action: "",
    last_kura_version: "",
  };
}

function groupByAgent(rows: Connection[]): Connection[][] {
  const groups: Connection[][] = [];
  for (const row of rows) {
    const last = groups.at(-1);
    if (last && last[0]?.agent_id === row.agent_id) last.push(row);
    else groups.push([row]);
  }
  return groups;
}

export default function WorkspaceConnectedProgramsRoute() {
  const workspace = useWorkspace();
  const connections = useWorkspaceConnections(workspace.id);
  const membersQuery = useMembers(workspace.id);
  const projects = useProjects(workspace.id).data ?? [];
  const access = useWorkspaceAccess(workspace);
  const revoke = useRevokeApiKey();

  const [renamingKey, setRenamingKey] = useState<ConnectionKey | null>(null);
  const [editingKey, setEditingKey] = useState<ApiKey | null>(null);
  const [disconnecting, setDisconnecting] = useState<Connection | null>(null);
  const [editingAgent, setEditingAgent] = useState<MemberUser | null>(null);
  const [removingAgent, setRemovingAgent] = useState<Removal | null>(null);

  const members = membersQuery.data ?? [];
  const memberUser = (id: string) => members.find((item) => item.user.id === id)?.user;

  const connectButton = access.writeShared && (
    <Button asChild>
      <Link to="/settings/connect">
        <Plus aria-hidden="true" className="bar-icon" />
        {t("settings.programs.connect")}
      </Link>
    </Button>
  );

  return (
    <SettingsPage title={t("settings.page.connectedPrograms")} actions={connectButton}>
      <Loaded query={connections} skeleton={<ConnectedProgramsSkeleton />}>
        {(data) => {
          const ownPrograms = data.filter((row) => row.own && !row.of_runner_agent);
          const runnerKeys = data.filter((row) => row.own && row.of_runner_agent);
          const others = data.filter((row) => !row.own);

          if (ownPrograms.length === 0 && runnerKeys.length === 0 && others.length === 0) {
            return (
              <EmptyState
                icon={Plug}
                title={t("settings.programs.empty")}
                description={t("settings.programs.emptyHint")}
                action={
                  access.writeShared && (
                    <Button variant="outline" asChild>
                      <Link to="/settings/connect">{t("settings.programs.connect")}</Link>
                    </Button>
                  )
                }
              />
            );
          }

          return (
            <div className="grid min-w-0 grid-cols-1 gap-8">
              {ownPrograms.length > 0 && (
                <ConnectionTable
                  label={t("settings.page.connectedPrograms")}
                  rows={ownPrograms}
                  projects={projects}
                  onRenameComputer={setRenamingKey}
                  onEditKey={(row) => {
                    const key = toApiKey(row);
                    if (key) setEditingKey(key);
                  }}
                  onDisconnect={setDisconnecting}
                  onRenameAgent={(row) => {
                    const user = memberUser(row.agent_id);
                    if (user) setEditingAgent(user);
                  }}
                  onRemoveAgent={(row) => {
                    const user = memberUser(row.agent_id);
                    if (user) setRemovingAgent(removalOf(user, members));
                  }}
                />
              )}

              {runnerKeys.length > 0 && (
                <Section
                  title={t("settings.programs.runnerKeys")}
                  description={t("settings.programs.runnerKeysHint")}
                >
                  <ConnectionTable
                    label={t("settings.programs.runnerKeys")}
                    rows={runnerKeys}
                    projects={projects}
                    onRenameComputer={setRenamingKey}
                    onEditKey={(row) => {
                      const key = toApiKey(row);
                      if (key) setEditingKey(key);
                    }}
                    onDisconnect={setDisconnecting}
                    onRenameAgent={() => {}}
                    onRemoveAgent={() => {}}
                  />
                </Section>
              )}

              {others.length > 0 && (
                <Section title={t("settings.programs.others")}>
                  <div className="@container min-w-0">
                    <table
                      aria-label={t("settings.programs.others")}
                      className="block w-full min-w-0 text-sm"
                    >
                      <thead className="block @max-xl:hidden">
                        <tr
                          className={cn(
                            "grid h-9 items-center gap-x-4 border-b text-left text-[13px] text-muted-foreground",
                            othersGridCols,
                          )}
                        >
                          <th scope="col" className="font-normal">
                            {t("settings.programs.col.program")}
                          </th>
                          <th scope="col" className="font-normal">
                            {t("settings.programs.col.owner")}
                          </th>
                          <th scope="col" className="font-normal">
                            {t("settings.programs.col.lastUsed")}
                          </th>
                        </tr>
                      </thead>
                      <tbody className="block divide-y border-b">
                        {others.map((row) => {
                          const lastUsed = lastUsedText(row.last_used_at);
                          return (
                            <tr
                              key={row.agent_id}
                              className={cn(
                                "min-h-12 items-center @xl:grid @xl:gap-x-4 @max-xl:flex @max-xl:flex-col @max-xl:items-stretch @max-xl:justify-center @max-xl:gap-0.5 @max-xl:py-3",
                                othersGridCols,
                              )}
                            >
                              <td className="flex min-w-0 items-center gap-3 @max-xl:hidden">
                                {row.program ? (
                                  <ProgramLogo program={row.program} className="size-[18px]" />
                                ) : (
                                  <Plug
                                    aria-hidden="true"
                                    className="size-[18px] shrink-0 text-muted-foreground"
                                  />
                                )}
                                <span className="truncate font-medium text-foreground">
                                  {row.agent_name}
                                </span>
                              </td>
                              <td className="truncate text-muted-foreground @max-xl:hidden">
                                {row.owner_name}
                              </td>
                              <td
                                className="truncate text-muted-foreground tabular-nums @max-xl:hidden"
                                title={
                                  row.last_used_at ? formatDateTime(row.last_used_at) : undefined
                                }
                              >
                                {lastUsed}
                              </td>

                              <td className="hidden min-w-0 flex-col gap-0.5 @max-xl:flex">
                                <div className="flex min-w-0 items-center gap-2.5">
                                  {row.program ? (
                                    <ProgramLogo program={row.program} className="size-[18px]" />
                                  ) : (
                                    <Plug
                                      aria-hidden="true"
                                      className="size-[18px] shrink-0 text-muted-foreground"
                                    />
                                  )}
                                  <span className="min-w-0 flex-1 truncate font-medium text-foreground">
                                    {row.agent_name}
                                  </span>
                                </div>
                                <div className="truncate pl-[28px] text-muted-foreground text-xs">
                                  {[row.owner_name, lastUsed].filter(Boolean).join(" · ")}
                                </div>
                              </td>
                            </tr>
                          );
                        })}
                      </tbody>
                    </table>
                  </div>
                </Section>
              )}
            </div>
          );
        }}
      </Loaded>

      <Modal
        open={renamingKey !== null}
        onOpenChange={() => setRenamingKey(null)}
        title={t("settings.programs.renameComputer")}
      >
        {renamingKey && (
          <RenameComputerForm apiKey={renamingKey} onDone={() => setRenamingKey(null)} />
        )}
      </Modal>
      <EditKeyDialog apiKey={editingKey} onClose={() => setEditingKey(null)} />
      <ConfirmDialog
        open={disconnecting !== null}
        onOpenChange={() => setDisconnecting(null)}
        title={
          disconnecting?.key
            ? t("settings.programs.disconnectKeyTitle", {
                name: disconnecting.key.name,
                kind: keyKindLabel(disconnecting.key.kind),
              })
            : t("settings.programs.disconnectTitle", {
                name: disconnecting?.agent_name ?? "",
              })
        }
        description={revokeHintText(
          t("settings.programs.disconnectHint", {
            name: disconnecting?.key?.name ?? disconnecting?.agent_name ?? "",
          }),
          disconnecting?.key ? disconnecting.key.last_used_at : disconnecting?.last_used_at,
        )}
        confirmLabel={t("settings.programs.disconnect")}
        onConfirm={() => revoke.mutateAsync(disconnecting?.key?.id ?? "")}
      />
      <Modal
        open={editingAgent !== null}
        onOpenChange={() => setEditingAgent(null)}
        title={t("settings.editItem", { name: editingAgent?.name ?? "" })}
      >
        {editingAgent && (
          <EditAgentForm agent={editingAgent} onDone={() => setEditingAgent(null)} />
        )}
      </Modal>
      <RemoveAgentDialog
        workspaceId={workspace.id}
        removal={removingAgent}
        onClose={() => setRemovingAgent(null)}
      />
    </SettingsPage>
  );
}

function ConnectionTable({
  label,
  rows,
  projects,
  onRenameComputer,
  onEditKey,
  onDisconnect,
  onRenameAgent,
  onRemoveAgent,
}: {
  label: string;
  rows: Connection[];
  projects: Project[];
  onRenameComputer: (key: ConnectionKey) => void;
  onEditKey: (row: Connection) => void;
  onDisconnect: (row: Connection) => void;
  onRenameAgent: (row: Connection) => void;
  onRemoveAgent: (row: Connection) => void;
}) {
  const groups = groupByAgent(rows);
  return (
    <div className="@container min-w-0">
      <table aria-label={label} className="block w-full min-w-0 text-sm">
        <thead className="block @max-xl:hidden">
          <tr
            className={cn(
              "grid h-9 items-center gap-x-4 border-b text-left text-[13px] text-muted-foreground",
              gridCols,
            )}
          >
            <th scope="col" className="font-normal">
              {t("settings.programs.col.program")}
            </th>
            <th scope="col" className="font-normal">
              {t("settings.programs.col.computer")}
            </th>
            <th scope="col" className="font-normal">
              {t("settings.programs.col.rights")}
            </th>
            <th scope="col" className="font-normal">
              {t("settings.programs.col.projects")}
            </th>
            <th scope="col" className="font-normal">
              {t("settings.programs.col.lastUsed")}
            </th>
            <th scope="col" className="font-normal" />
          </tr>
        </thead>
        <tbody className="block">
          {groups.map((group) =>
            group.map((row, index) => {
              const isFirst = index === 0;
              const isLast = index === group.length - 1;
              const key = row.key;
              const computer = key ? key.name : t("settings.programs.noConnection");
              const keyMeta = key
                ? `${keyKindLabel(key.kind)} · ${formatDay(toDay(new Date(key.created_at)))}`
                : "";
              const rights = key ? rightsText(key) : "—";
              const proj = key ? projectsText(key, projects) : "—";
              const lastUsed = lastUsedText(row.last_used_at);
              const lastUsedTitle = key?.last_used_at
                ? [formatDateTime(key.last_used_at), key.last_used_via?.toUpperCase()]
                    .filter(Boolean)
                    .join(" · ")
                : undefined;
              const menuLabel = t("common.actionsFor", {
                name: key ? `${row.agent_name} · ${key.name}` : row.agent_name,
              });
              const renderMenu = () => (
                <RowMenu label={menuLabel} className="pull-end shrink-0">
                  {key ? (
                    <>
                      <DropdownMenuItem onSelect={() => onRenameComputer(key)}>
                        <Pencil aria-hidden="true" />
                        {t("settings.programs.renameComputer")}
                      </DropdownMenuItem>
                      <DropdownMenuItem onSelect={() => onEditKey(row)}>
                        <Shield aria-hidden="true" />
                        {t("settings.programs.rightsAndProjects")}
                      </DropdownMenuItem>
                      <DropdownMenuSeparator />
                      <DropdownMenuItem variant="destructive" onSelect={() => onDisconnect(row)}>
                        <Unplug aria-hidden="true" />
                        {t("settings.programs.disconnect")}
                      </DropdownMenuItem>
                    </>
                  ) : (
                    <>
                      <DropdownMenuItem onSelect={() => onRenameAgent(row)}>
                        <Pencil aria-hidden="true" />
                        {t("settings.rename")}
                      </DropdownMenuItem>
                      <DropdownMenuSeparator />
                      <DropdownMenuItem variant="destructive" onSelect={() => onRemoveAgent(row)}>
                        <Trash2 aria-hidden="true" />
                        {t("common.delete")}
                      </DropdownMenuItem>
                    </>
                  )}
                </RowMenu>
              );

              return (
                <tr
                  key={key ? key.id : `agent-${row.agent_id}`}
                  className={cn(
                    "min-h-12 items-center border-b @xl:grid @xl:gap-x-4 @xl:py-2 @max-xl:flex @max-xl:flex-col @max-xl:items-stretch @max-xl:justify-center @max-xl:gap-0.5 @max-xl:py-3",
                    !isLast && "border-b-transparent",
                    gridCols,
                  )}
                >
                  {/* Desktop cells */}
                  <td className="flex min-w-0 items-center gap-3 @max-xl:hidden">
                    {isFirst && (
                      <>
                        {row.program ? (
                          <ProgramLogo program={row.program} className="size-[18px]" />
                        ) : (
                          <Plug
                            aria-hidden="true"
                            className="size-[18px] shrink-0 text-muted-foreground"
                          />
                        )}
                        <span className="truncate font-medium text-foreground">
                          {row.agent_name}
                        </span>
                      </>
                    )}
                  </td>
                  <td
                    className={cn(
                      "min-w-0 @max-xl:hidden",
                      key ? "text-foreground" : "text-muted-foreground",
                    )}
                  >
                    <div className="truncate">{computer}</div>
                    {key && (
                      <div
                        className="truncate text-muted-foreground text-xs tabular-nums"
                        title={formatDateTime(key.created_at)}
                      >
                        {keyMeta}
                      </div>
                    )}
                  </td>
                  <td className="truncate text-muted-foreground @max-xl:hidden">{rights}</td>
                  <td className="truncate text-muted-foreground @max-xl:hidden">{proj}</td>
                  <td
                    className="truncate text-muted-foreground tabular-nums @max-xl:hidden"
                    title={lastUsedTitle}
                  >
                    {lastUsed}
                  </td>
                  <td className="flex justify-end @max-xl:hidden">{renderMenu()}</td>

                  {/* Phone two-line layout */}
                  <td className="hidden min-w-0 flex-col gap-0.5 @max-xl:flex">
                    <div className="flex min-w-0 items-center gap-2.5">
                      {isFirst ? (
                        row.program ? (
                          <ProgramLogo program={row.program} className="size-[18px]" />
                        ) : (
                          <Plug
                            aria-hidden="true"
                            className="size-[18px] shrink-0 text-muted-foreground"
                          />
                        )
                      ) : (
                        <span aria-hidden="true" className="size-[18px] shrink-0" />
                      )}
                      <span className="min-w-0 flex-1 truncate">
                        {isFirst ? (
                          <>
                            <span className="font-medium text-foreground">{row.agent_name}</span>
                            <span className="ml-2 text-muted-foreground">{computer}</span>
                          </>
                        ) : (
                          <span className="text-foreground">{computer}</span>
                        )}
                      </span>
                      {renderMenu()}
                    </div>
                    <div className="truncate pl-[28px] text-muted-foreground text-xs tabular-nums">
                      {[keyMeta, key ? rights : "", key ? proj : "", lastUsed]
                        .filter(Boolean)
                        .join(" · ")}
                    </div>
                  </td>
                </tr>
              );
            }),
          )}
        </tbody>
      </table>
    </div>
  );
}

function RenameComputerForm({ apiKey, onDone }: { apiKey: ConnectionKey; onDone: () => void }) {
  const update = useUpdateApiKey();
  const [name, setName] = useState(apiKey.name);
  return (
    <Form
      onSubmit={async () => {
        await update.mutateAsync({ id: apiKey.id, name: name.trim() });
        onDone();
      }}
      submitLabel={t("settings.save")}
      pending={update.isPending}
      error={update.error}
      disabled={!name.trim() || name.trim() === apiKey.name}
    >
      <TextField
        label={t("settings.programs.computerName")}
        required
        maxLength={60}
        autoComplete="off"
        autoFocus
        value={name}
        onChange={(event) => setName(event.target.value)}
      />
    </Form>
  );
}
