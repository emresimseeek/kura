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
import { Choice } from "@/components/choice";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Section } from "@/components/layout";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatDateTime } from "@/lib/format";
import { CheckRow, CopyField, Form, Modal, SelectField } from "../components/form";
import { Loaded, RowActions, Rows, RowText } from "../components/layout";
import { SettingsPage } from "../settings-page";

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
      description={manage ? undefined : t("settings.readOnly")}
      actions={
        manage && <Button onClick={() => setInviting(true)}>{t("settings.members.invite")}</Button>
      }
    >
      <Loaded query={members}>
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
                  <UserAvatar user={member.user} decorative />
                  <RowText
                    title={member.user.name}
                    meta={
                      <>
                        {member.user.email}
                        {member.limited && ` · ${t("settings.members.limited")}`}
                      </>
                    }
                  />
                  {locked ? (
                    <span className="text-muted-foreground">{t(`common.role.${member.role}`)}</span>
                  ) : (
                    <RowActions>
                      {limitable(member.role) && (
                        <Button variant="ghost" size="sm" onClick={() => setLimiting(member)}>
                          {t("settings.members.projects")}
                        </Button>
                      )}
                      <Choice
                        label={t("settings.members.roleFor", { name: member.user.name })}
                        value={member.role}
                        options={roles.map(roleOption)}
                        onChange={(role) =>
                          update.mutate({ userId: member.user.id, role: role as WorkspaceRole })
                        }
                      />
                      <Button variant="ghost" size="sm" onClick={() => setRemoving(member)}>
                        {t("settings.remove")}
                      </Button>
                    </RowActions>
                  )}
                </>
              );
            }}
          </Rows>
        )}
      </Loaded>
      {manage && <Invitations />}
      <Modal open={inviting} onOpenChange={setInviting} title={t("settings.members.invite")}>
        <InviteForm onDone={() => setInviting(false)} />
      </Modal>
      <Modal
        open={limiting !== null}
        onOpenChange={() => setLimiting(null)}
        title={t("settings.members.access", { name: limiting?.user.name ?? "" })}
      >
        {limiting && <LimitForm member={limiting} onDone={() => setLimiting(null)} />}
      </Modal>
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={() => setRemoving(null)}
        title={t("settings.members.removeTitle", { name: removing?.user.name ?? "" })}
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
        <Button onClick={onDone}>{t("settings.done")}</Button>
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
        {renew.data && (
          <div className="mb-3">
            <CopyField label={t("settings.members.link")} value={renew.data.url} once />
          </div>
        )}
        <Loaded query={invitations}>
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
                  <RowActions>
                    <Button variant="ghost" size="sm" onClick={() => renew.mutate(invitation.id)}>
                      {t("settings.members.renew")}
                    </Button>
                    <Button variant="ghost" size="sm" onClick={() => setRemoving(invitation)}>
                      {t("settings.members.withdraw")}
                    </Button>
                  </RowActions>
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
