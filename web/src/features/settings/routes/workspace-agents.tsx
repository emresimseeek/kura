import { Link } from "@tanstack/react-router";
import { Bot, CircleStop, KeyRound, Pencil, Play, Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import { useAccount, useApiKeys } from "@/api/account";
import { namesOf, useMembers, useUpdateMember, useWorkspaceAccess } from "@/api/members";
import type { MemberUser, WorkspaceRole } from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { Actions } from "@/components/layout";
import { RowMenu } from "@/components/row-menu";
import { Button } from "@/components/ui/button";
import { DropdownMenuItem, DropdownMenuSeparator } from "@/components/ui/dropdown-menu";
import { UserAvatar } from "@/components/user-avatar";
import { WorkspaceUsage } from "@/features/planning/usage-report";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { personName } from "@/lib/person";
import { CreateAgentForm, EditAgentForm } from "../components/agent-form";
import {
  MergeForm,
  NameOffer,
  NameRows,
  otherPrograms,
  type Removal,
  RemoveAgentDialog,
  removalOf,
} from "../components/agent-names";
import { PauseDialog, ResumeDialog } from "../components/agent-pause";
import { type KeyGroup, KeyGroupList } from "../components/api-keys";
import { Modal } from "../components/form";
import { NewKeyDialog } from "../components/key-form";
import { useKeyOwners } from "../components/key-parts";
import { Loaded, RowText, rowClass } from "../components/layout";
import { RoleChoice } from "../components/role";
import { SettingsPage } from "../settings-page";
import { AgentsSkeleton } from "../skeletons";

export default function WorkspaceAgentsRoute() {
  const workspace = useWorkspace();
  const account = useAccount();
  const members = useMembers(workspace.id);
  const update = useUpdateMember(workspace.id);
  const [editing, setEditing] = useState<MemberUser | "new" | null>(null);
  const [keyFor, setKeyFor] = useState<string | null>(null);
  const [merging, setMerging] = useState<MemberUser | null>(null);
  const [removing, setRemoving] = useState<Removal | null>(null);
  const [pausing, setPausing] = useState<MemberUser | null>(null);
  const [resuming, setResuming] = useState<MemberUser | null>(null);
  const all = members.data ?? [];
  const access = useWorkspaceAccess(workspace);
  const owners = useKeyOwners();
  const allKeys = useApiKeys().data;
  const inUse = allKeys?.filter((key) => key.revoked_at === null);
  const create = access.writeShared && (
    <Button onClick={() => setEditing("new")}>
      <Plus aria-hidden="true" className="bar-icon" />
      {t("settings.agents.create")}
    </Button>
  );

  return (
    <SettingsPage title={t("settings.page.agents")} actions={create}>
      <Loaded query={members} skeleton={<AgentsSkeleton />}>
        {(data) => {
          const agents = data.filter(({ user }) => user.kind === "agent" && !user.program_of);
          if (agents.length === 0) {
            return (
              <EmptyState
                icon={Bot}
                title={t("settings.agents.empty")}
                description={t("settings.agents.emptyHint")}
                action={
                  <>
                    {create && (
                      <Button variant="outline" onClick={() => setEditing("new")}>
                        {t("settings.agents.create")}
                      </Button>
                    )}
                    <Button variant="ghost" asChild>
                      <Link to="/settings/connect">{t("settings.keys.connectLink")}</Link>
                    </Button>
                  </>
                }
              />
            );
          }
          const groups: KeyGroup[] = agents.map((member) => {
            const own = member.user.owner_id === account.id;
            const manage = own || access.manage;
            const owner = data.find((item) => item.user.id === member.user.owner_id)?.user.name;
            const names = namesOf(data, member.user.id);
            const agentKeys = own
              ? (inUse?.filter((key) => key.user_id === member.user.id) ?? [])
              : [];
            // Said only where it tells the agent from the names below it.
            const programs = names.length > 0 && otherPrograms(member.user);
            return {
              id: member.user.id,
              showKeys: own && inUse !== undefined,
              keys: agentKeys,
              empty: <p className="py-2 pl-7 text-muted-foreground text-xs">{t("keys.noKey")}</p>,
              header: (
                <div className={rowClass}>
                  <UserAvatar user={member.user} size="sm" decorative />
                  <RowText
                    title={member.user.name}
                    meta={[
                      owner,
                      programs,
                      member.user.paused_at !== null && t("issues.agent.stopped"),
                    ]
                      .filter(Boolean)
                      .join(" · ")}
                  />
                  {manage ? (
                    <Actions className="text-muted-foreground">
                      {own && (
                        <Button
                          variant="ghost"
                          size="sm"
                          aria-label={t("keys.createFor", { name: personName(member.user) })}
                          className="@max-xl:w-7 @max-xl:px-0"
                          onClick={() => setKeyFor(member.user.id)}
                        >
                          <KeyRound aria-hidden="true" className="size-4" />
                          <span className="@max-xl:hidden">{t("settings.keys.create")}</span>
                        </Button>
                      )}
                      <RoleChoice
                        label={t("settings.members.roleFor", { name: personName(member.user) })}
                        value={member.role}
                        options={(["member", "viewer"] as const).map((value) => ({
                          value,
                          label: t(`common.role.${value}`),
                        }))}
                        onChange={(role) =>
                          update.mutate({ userId: member.user.id, role: role as WorkspaceRole })
                        }
                      />
                      <RowMenu label={t("common.actionsFor", { name: personName(member.user) })}>
                        {own && (
                          <>
                            <DropdownMenuItem onSelect={() => setEditing(member.user)}>
                              <Pencil aria-hidden="true" />
                              {t("settings.edit")}
                            </DropdownMenuItem>
                            {member.user.paused_at === null ? (
                              <DropdownMenuItem onSelect={() => setPausing(member.user)}>
                                <CircleStop aria-hidden="true" />
                                {t("settings.agents.stopAll")}
                              </DropdownMenuItem>
                            ) : (
                              <DropdownMenuItem onSelect={() => setResuming(member.user)}>
                                <Play aria-hidden="true" />
                                {t("settings.agents.resume")}
                              </DropdownMenuItem>
                            )}
                            <DropdownMenuSeparator />
                          </>
                        )}
                        <DropdownMenuItem
                          variant="destructive"
                          onSelect={() => setRemoving(removalOf(member.user, data))}
                        >
                          <Trash2 aria-hidden="true" />
                          {t("settings.remove")}
                        </DropdownMenuItem>
                      </RowMenu>
                    </Actions>
                  ) : (
                    <span className="text-muted-foreground">{t(`common.role.${member.role}`)}</span>
                  )}
                </div>
              ),
              between: (
                <>
                  {own && (
                    <NameOffer
                      workspaceId={workspace.id}
                      agent={member.user}
                      alone={names.length === 0 && member.user.programs.length === 1}
                    />
                  )}
                  <NameRows
                    agent={member.user}
                    names={names}
                    own={own}
                    manage={manage}
                    onRename={setEditing}
                    onMerge={setMerging}
                    onRemove={(user) => setRemoving(removalOf(user, data))}
                  />
                </>
              ),
            };
          });
          return <KeyGroupList groups={groups} label={t("settings.page.agents")} />;
        }}
      </Loaded>
      <WorkspaceUsage workspaceId={workspace.id} />
      <Modal
        open={editing !== null}
        onOpenChange={() => setEditing(null)}
        title={
          editing === "new"
            ? t("settings.agents.create")
            : t("settings.editItem", { name: editing?.name ?? "" })
        }
      >
        {editing === "new" ? (
          <CreateAgentForm
            existingNames={all.map((member) => member.user.name)}
            onDone={() => setEditing(null)}
          />
        ) : editing ? (
          <EditAgentForm agent={editing} onDone={() => setEditing(null)} />
        ) : null}
      </Modal>
      <NewKeyDialog
        open={keyFor !== null}
        owners={owners}
        ownerId={keyFor ?? undefined}
        onClose={() => setKeyFor(null)}
      />
      <Modal
        open={merging !== null}
        onOpenChange={() => setMerging(null)}
        title={t("settings.agents.mergeTitle", { name: merging?.name ?? "" })}
      >
        {merging && (
          <MergeForm
            workspaceId={workspace.id}
            name={merging}
            members={all}
            onDone={() => setMerging(null)}
          />
        )}
      </Modal>
      <RemoveAgentDialog
        workspaceId={workspace.id}
        removal={removing}
        onClose={() => setRemoving(null)}
      />
      <PauseDialog agent={pausing} members={all} onClose={() => setPausing(null)} />
      <ResumeDialog agent={resuming} members={all} onClose={() => setResuming(null)} />
    </SettingsPage>
  );
}
