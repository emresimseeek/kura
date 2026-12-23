import { Bot, CircleStop, KeyRound, Pencil, Play, Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import { useAccount, useApiKeys } from "@/api/account";
import {
  namesOf,
  useCreateAgent,
  useMembers,
  useRenameAgent,
  useUpdateMember,
  useWorkspaceAccess,
} from "@/api/members";
import type { MemberUser, WorkspaceRole } from "@/api/types";
import { Actions, Section } from "@/components/layout";
import { RowMenu } from "@/components/row-menu";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { DropdownMenuItem, DropdownMenuSeparator } from "@/components/ui/dropdown-menu";
import { UserAvatar } from "@/components/user-avatar";
import { WorkspaceUsage } from "@/features/planning/usage-report";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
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
import { KeyTable } from "../components/api-keys";
import { Form, Modal } from "../components/form";
import { NewKeyDialog } from "../components/key-form";
import { useKeyOwners } from "../components/key-parts";
import { Loaded, Rows, RowText } from "../components/layout";
import { RoleChoice } from "../components/role";
import { SettingsPage } from "../settings-page";
import { AgentsSkeleton } from "../skeletons";

export default function WorkspaceAgentsRoute() {
  const workspace = useWorkspace();
  const account = useAccount();
  const members = useMembers(workspace.id);
  const update = useUpdateMember(workspace.id);
  const [naming, setNaming] = useState<MemberUser | "new" | null>(null);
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
  // The own agents that work here. Nobody sees the keys of others.
  const here = owners.filter((owner) => owner.workspaces.includes(workspace.id));
  const keys = inUse?.filter((key) => here.some((owner) => owner.id === key.user_id));
  const create = access.writeShared && (
    <Button onClick={() => setNaming("new")}>
      <Plus aria-hidden="true" className="bar-icon" />
      {t("settings.agents.create")}
    </Button>
  );

  return (
    <SettingsPage wide="very" title={t("settings.page.agents")} actions={create}>
      <Loaded query={members} skeleton={<AgentsSkeleton />}>
        {(data) => (
          <Rows
            items={data.filter(({ user }) => user.kind === "agent" && !user.program_of)}
            rowKey={(member) => member.user.id}
            empty={{
              icon: Bot,
              title: t("settings.agents.empty"),
              description: t("settings.agents.emptyHint"),
              action: create && (
                <Button variant="outline" onClick={() => setNaming("new")}>
                  {t("settings.agents.create")}
                </Button>
              ),
            }}
            below={({ user }) => {
              const own = user.owner_id === account.id;
              const names = namesOf(data, user.id);
              return (
                <>
                  {own && (
                    <NameOffer
                      workspaceId={workspace.id}
                      agent={user}
                      alone={names.length === 0 && user.programs.length === 1}
                    />
                  )}
                  <NameRows
                    agent={user}
                    names={names}
                    own={own}
                    manage={own || access.manage}
                    onRename={setNaming}
                    onMerge={setMerging}
                    onRemove={(user) => setRemoving(removalOf(user, data))}
                  />
                </>
              );
            }}
          >
            {(member) => {
              const own = member.user.owner_id === account.id;
              const manage = own || access.manage;
              const owner = data.find((item) => item.user.id === member.user.owner_id)?.user.name;
              const count = inUse?.filter((key) => key.user_id === member.user.id).length;
              // Said only where it tells the agent from the names below it.
              const programs =
                namesOf(data, member.user.id).length > 0 && otherPrograms(member.user);
              const held =
                own &&
                count !== undefined &&
                (count > 0 ? t("keys.count", { count }) : t("keys.noKey"));
              return (
                <>
                  <UserAvatar user={member.user} size="sm" decorative />
                  <RowText
                    title={member.user.name}
                    meta={[
                      owner,
                      held,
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
                          aria-label={t("keys.createFor", { name: member.user.name })}
                          className="@max-xl:w-7 @max-xl:px-0"
                          onClick={() => setKeyFor(member.user.id)}
                        >
                          <KeyRound aria-hidden="true" className="size-4" />
                          <span className="@max-xl:hidden">{t("settings.keys.create")}</span>
                        </Button>
                      )}
                      <RoleChoice
                        label={t("settings.members.roleFor", { name: member.user.name })}
                        value={member.role}
                        options={(["member", "viewer"] as const).map((value) => ({
                          value,
                          label: t(`common.role.${value}`),
                        }))}
                        onChange={(role) =>
                          update.mutate({ userId: member.user.id, role: role as WorkspaceRole })
                        }
                      />
                      <RowMenu label={t("common.actionsFor", { name: member.user.name })}>
                        {own && (
                          <>
                            <DropdownMenuItem onSelect={() => setNaming(member.user)}>
                              <Pencil aria-hidden="true" />
                              {t("settings.rename")}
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
                </>
              );
            }}
          </Rows>
        )}
      </Loaded>
      {keys && here.length > 0 && (
        <Section title={t("keys.ofAgents")} detail={keys.length || undefined}>
          {keys.length > 0 ? (
            <KeyTable keys={keys} owners={owners} label={t("keys.ofAgents")} />
          ) : (
            <p className="text-muted-foreground">{t("keys.noneOfAgents")}</p>
          )}
        </Section>
      )}
      <WorkspaceUsage workspaceId={workspace.id} />
      <Modal
        open={naming !== null}
        onOpenChange={() => setNaming(null)}
        title={naming === "new" ? t("settings.agents.create") : t("settings.rename")}
      >
        {naming && (
          <NameForm agent={naming === "new" ? null : naming} onDone={() => setNaming(null)} />
        )}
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

function NameForm({ agent, onDone }: { agent: MemberUser | null; onDone: () => void }) {
  const workspace = useWorkspace();
  const create = useCreateAgent(workspace.id);
  const rename = useRenameAgent(workspace.id);
  const [name, setName] = useState(agent?.name ?? "");
  return (
    <Form
      onSubmit={async () => {
        if (agent) await rename.mutateAsync({ id: agent.id, name });
        else await create.mutateAsync(name);
        onDone();
      }}
      submitLabel={agent ? t("settings.rename") : t("settings.agents.create")}
      pending={create.isPending || rename.isPending}
      error={create.error ?? rename.error}
    >
      <TextField
        label={t("settings.name")}
        required
        maxLength={80}
        autoComplete="off"
        value={name}
        onChange={(event) => setName(event.target.value)}
      />
    </Form>
  );
}
