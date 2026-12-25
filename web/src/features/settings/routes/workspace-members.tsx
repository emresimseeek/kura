import { FolderKanban, Link2, Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import { useAccount } from "@/api/account";
import {
  useCreateInvitation,
  useDeleteInvitation,
  useInvitations,
  useMembers,
  useRemoveMember,
  useRenewInvitation,
  useUpdateMember,
} from "@/api/members";
import { useProjects } from "@/api/projects";
import type { Invitation, InvitationRole, Member, WorkspaceRole } from "@/api/types";
import { canManageWorkspace } from "@/api/workspaces";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Actions, Section } from "@/components/layout";
import { PersonName } from "@/components/person-name";
import { RowMenu } from "@/components/row-menu";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { DropdownMenuItem, DropdownMenuSeparator } from "@/components/ui/dropdown-menu";
import { UserAvatar } from "@/components/user-avatar";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatDateTime } from "@/lib/format";
import { personName } from "@/lib/person";
import { AgentsHint } from "../components/agents-hint";
import { CheckRow, CopyField, DoneFooter, Form, Modal, SelectField } from "../components/form";
import { Loaded, NoMenu, Rows, RowText } from "../components/layout";
import { FixedRole, RoleChoice } from "../components/role";
import { SettingsPage } from "../settings-page";
import { MembersSkeleton, RowsSkeleton } from "../skeletons";

const roleOption = (value: WorkspaceRole) => ({ value, label: t(`common.role.${value}`) });
/** Only members and viewers can be kept to chosen projects. */
const limitable = (role: WorkspaceRole) => role === "member" || role === "viewer";

export default function WorkspaceMembersRoute() {
  const workspace = useWorkspace();
  const account = useAccount();
  const members = useMembers(workspace.id);
  const update = useUpdateMember(workspace.id);
  const remove = useRemoveMember(workspace.id);
  const [removing, setRemoving] = useState<Member | null>(null);
  const [limiting, setLimiting] = useState<Member | null>(null);
  const [inviting, setInviting] = useState(false);
  const manage = canManageWorkspace(workspace);
  // Only owners give or take the role of owner.
  const roles: WorkspaceRole[] =
    workspace.role === "owner"
      ? ["owner", "admin", "member", "viewer"]
      : ["admin", "member", "viewer"];

  return (
    <SettingsPage
      title={t("settings.page.members")}
      howTo="members"
      description={
        <>
          {!manage && `${t("settings.readOnly")} `}
          <AgentsHint workspace={workspace} />
        </>
      }
      actions={
        manage && (
          <Button onClick={() => setInviting(true)}>
            <Plus aria-hidden="true" className="bar-icon" />
            {t("settings.members.invite")}
          </Button>
        )
      }
    >
      <Loaded query={members} skeleton={<MembersSkeleton role={manage} />}>
        {(data) => (
          <Rows
            items={data.filter((member) => member.user.kind === "human")}
            rowKey={(member) => member.user.id}
            empty={{ title: t("common.noResults") }}
          >
            {(member) => {
              const locked =
                !manage ||
                member.user.id === account.id ||
                (member.role === "owner" && workspace.role !== "owner");
              return (
                <>
                  <UserAvatar user={member.user} size="sm" decorative />
                  <RowText
                    title={<PersonName user={member.user} />}
                    meta={
                      <>
                        {member.user.email}
                        {member.limited && ` · ${t("settings.members.limited")}`}
                      </>
                    }
                  />
                  {!manage ? (
                    <span className="text-muted-foreground">{t(`common.role.${member.role}`)}</span>
                  ) : (
                    <Actions className="text-muted-foreground">
                      {locked ? (
                        <>
                          <FixedRole>{t(`common.role.${member.role}`)}</FixedRole>
                          <NoMenu />
                        </>
                      ) : (
                        <>
                          <RoleChoice
                            label={t("settings.members.roleFor", {
                              name: personName(member.user),
                            })}
                            value={member.role}
                            options={roles.map(roleOption)}
                            onChange={(role) =>
                              update.mutate({ userId: member.user.id, role: role as WorkspaceRole })
                            }
                          />
                          <RowMenu
                            label={t("common.actionsFor", { name: personName(member.user) })}
                          >
                            {limitable(member.role) && (
                              <>
                                <DropdownMenuItem onSelect={() => setLimiting(member)}>
                                  <FolderKanban aria-hidden="true" />
                                  {t("settings.members.projects")}
                                </DropdownMenuItem>
                                <DropdownMenuSeparator />
                              </>
                            )}
                            <DropdownMenuItem
                              variant="destructive"
                              onSelect={() => setRemoving(member)}
                            >
                              <Trash2 aria-hidden="true" />
                              {t("settings.remove")}
                            </DropdownMenuItem>
                          </RowMenu>
                        </>
                      )}
                    </Actions>
                  )}
                </>
              );
            }}
          </Rows>
        )}
      </Loaded>
      {/* Below the people, so not before it is known how many there are. */}
      {manage && members.data && <Invitations />}
      <Modal open={inviting} onOpenChange={setInviting} title={t("settings.members.invite")}>
        <InviteForm onDone={() => setInviting(false)} />
      </Modal>
      <Modal
        open={limiting !== null}
        onOpenChange={() => setLimiting(null)}
        title={t("settings.members.access", { name: limiting ? personName(limiting.user) : "" })}
      >
        {limiting && <LimitForm member={limiting} onDone={() => setLimiting(null)} />}
      </Modal>
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={() => setRemoving(null)}
        title={t("settings.members.removeTitle", {
          name: removing ? personName(removing.user) : "",
        })}
        description={t("settings.members.removeHint")}
        confirmLabel={t("settings.remove")}
        onConfirm={() => remove.mutateAsync(removing?.user.id ?? "")}
      />
    </SettingsPage>
  );
}

function ProjectChecks({
  chosen,
  onChange,
}: {
  chosen: string[];
  onChange: (chosen: string[]) => void;
}) {
  const workspace = useWorkspace();
  const projects = useProjects(workspace.id).data ?? [];
  return (
    <div className="grid max-h-48 gap-2 overflow-y-auto">
      {projects.map((project) => (
        <CheckRow
          key={project.id}
          label={project.name}
          checked={chosen.includes(project.id)}
          onChange={(on) =>
            onChange(on ? [...chosen, project.id] : chosen.filter((id) => id !== project.id))
          }
        />
      ))}
    </div>
  );
}

function LimitForm({ member, onDone }: { member: Member; onDone: () => void }) {
  const update = useUpdateMember(useWorkspace().id);
  const [limited, setLimited] = useState(member.limited);
  const [chosen, setChosen] = useState(member.project_ids);
  return (
    <Form
      onSubmit={async () => {
        await update.mutateAsync({
          userId: member.user.id,
          limited,
          project_ids: limited ? chosen : [],
        });
        onDone();
      }}
      submitLabel={t("common.save")}
      pending={update.isPending}
      error={update.error}
    >
      <CheckRow label={t("settings.members.limit")} checked={limited} onChange={setLimited} />
      {limited && <ProjectChecks chosen={chosen} onChange={setChosen} />}
    </Form>
  );
}

function InviteForm({ onDone }: { onDone: () => void }) {
  const create = useCreateInvitation(useWorkspace().id);
  const [email, setEmail] = useState("");
  const [role, setRole] = useState<InvitationRole>("member");
  const [limited, setLimited] = useState(false);
  const [chosen, setChosen] = useState<string[]>([]);

  if (create.data) {
    return (
      <div className="grid gap-4">
        <CopyField label={t("settings.members.link")} value={create.data.url} once />
        <DoneFooter onDone={onDone} />
      </div>
    );
  }
  return (
    <Form
      onSubmit={() =>
        create.mutateAsync({
          email,
          role,
          project_ids: limited && limitable(role) ? chosen : undefined,
        })
      }
      submitLabel={t("settings.members.invite")}
      pending={create.isPending}
      error={create.error}
      disabled={limited && limitable(role) && chosen.length === 0}
    >
      <TextField
        label={t("settings.email")}
        type="email"
        autoComplete="off"
        required
        value={email}
        onChange={(event) => setEmail(event.target.value)}
      />
      <SelectField
        label={t("settings.role")}
        value={role}
        options={(["admin", "member", "viewer"] as const).map(roleOption)}
        onChange={(value) => setRole(value as InvitationRole)}
      />
      {limitable(role) && (
        <CheckRow label={t("settings.members.limit")} checked={limited} onChange={setLimited} />
      )}
      {limited && limitable(role) && <ProjectChecks chosen={chosen} onChange={setChosen} />}
    </Form>
  );
}

function Invitations() {
  const workspace = useWorkspace();
  const invitations = useInvitations(workspace.id);
  const renew = useRenewInvitation(workspace.id);
  const remove = useDeleteInvitation(workspace.id);
  const [removing, setRemoving] = useState<Invitation | null>(null);

  return (
    <>
      <Section title={t("settings.members.invitations")}>
        {renew.data && <CopyField label={t("settings.members.link")} value={renew.data.url} once />}
        <Loaded query={invitations} skeleton={<RowsSkeleton two rows={1} icons={1} />}>
          {(data) => (
            <Rows
              items={data}
              rowKey={(invitation) => invitation.id}
              empty={{ title: t("settings.members.noInvitations") }}
            >
              {(invitation) => (
                <>
                  <RowText
                    title={invitation.email}
                    meta={[
                      t(`common.role.${invitation.role}`),
                      invitation.limited && t("settings.members.limited"),
                      `${t("settings.expires")}: ${formatDateTime(invitation.expires_at)}`,
                    ]
                      .filter(Boolean)
                      .join(" · ")}
                  />
                  <Actions className="text-muted-foreground">
                    <RowMenu label={t("common.actionsFor", { name: invitation.email })}>
                      <DropdownMenuItem onSelect={() => renew.mutate(invitation.id)}>
                        <Link2 aria-hidden="true" />
                        {t("settings.members.renew")}
                      </DropdownMenuItem>
                      <DropdownMenuSeparator />
                      <DropdownMenuItem
                        variant="destructive"
                        onSelect={() => setRemoving(invitation)}
                      >
                        <Trash2 aria-hidden="true" />
                        {t("settings.members.withdraw")}
                      </DropdownMenuItem>
                    </RowMenu>
                  </Actions>
                </>
              )}
            </Rows>
          )}
        </Loaded>
      </Section>
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={() => setRemoving(null)}
        title={t("settings.members.withdrawTitle", { email: removing?.email ?? "" })}
        description={t("settings.members.withdrawHint")}
        confirmLabel={t("settings.members.withdraw")}
        onConfirm={() => remove.mutateAsync(removing?.id ?? "")}
      />
    </>
  );
}
