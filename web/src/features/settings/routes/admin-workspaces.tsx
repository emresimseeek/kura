import { Building2, Trash2, Users } from "lucide-react";
import { useState } from "react";
import {
  useAdminDeleteWorkspace,
  useAdminSetMember,
  useAdminUsers,
  useAdminWorkspace,
  useAdminWorkspaces,
} from "@/api/admin";
import type { AdminWorkspace, AdminWorkspaceDetail, UserKind, WorkspaceRole } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { IconButton } from "@/components/icon-button";
import { Actions, Section } from "@/components/layout";
import { PersonName } from "@/components/person-name";
import { DialogBody } from "@/components/ui/dialog";
import { t } from "@/i18n";
import { isProgramAgent, isRunnerAgent, personName } from "@/lib/person";
import { AgentsHint } from "../components/agents-hint";
import { Form, Modal, SelectField } from "../components/form";
import { Loaded, Rows, RowText } from "../components/layout";
import { RoleChoice } from "../components/role";
import { SettingsPage } from "../settings-page";
import { MembersSkeleton, WorkspacesSkeleton } from "../skeletons";

/** An agent never manages a workspace. */
const roleOptions = (kind: UserKind = "human") =>
  (kind === "agent"
    ? (["member", "viewer"] as const)
    : (["owner", "admin", "member", "viewer"] as const)
  ).map((value) => ({
    value,
    label: t(`common.role.${value}`),
  }));

export default function AdminWorkspacesRoute() {
  const workspaces = useAdminWorkspaces();
  const remove = useAdminDeleteWorkspace();
  const [open, setOpen] = useState<AdminWorkspace | null>(null);
  const [removing, setRemoving] = useState<AdminWorkspace | null>(null);

  return (
    <SettingsPage title={t("settings.page.workspaces")} description={<AgentsHint />}>
      <Loaded query={workspaces} skeleton={<WorkspacesSkeleton />}>
        {(data) => (
          <Rows
            items={data}
            rowKey={(workspace) => workspace.id}
            empty={{ icon: Building2, title: t("settings.workspaces.empty") }}
          >
            {(workspace) => (
              <>
                <RowText
                  title={workspace.name}
                  meta={`${t("settings.workspaces.members", {
                    count: workspace.members,
                  })}, ${t("settings.workspaces.projects", { count: workspace.projects })} · ${t(
                    "settings.workspaces.owners",
                    {
                      names:
                        workspace.owners.map((owner) => personName(owner)).join(", ") ||
                        t("common.none"),
                    },
                  )}`}
                />
                <Actions className="text-muted-foreground">
                  <IconButton
                    label={t("settings.workspaces.manage", { name: workspace.name })}
                    onClick={() => setOpen(workspace)}
                  >
                    <Users aria-hidden="true" />
                  </IconButton>
                  <IconButton
                    label={t("settings.deleteItem", { name: workspace.name })}
                    onClick={() => setRemoving(workspace)}
                  >
                    <Trash2 aria-hidden="true" />
                  </IconButton>
                </Actions>
              </>
            )}
          </Rows>
        )}
      </Loaded>
      <Modal
        open={open !== null}
        onOpenChange={() => setOpen(null)}
        title={t("settings.workspaces.manage", { name: open?.name ?? "" })}
        className="sm:max-w-lg"
      >
        <DialogBody>{open && <Members id={open.id} />}</DialogBody>
      </Modal>
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={() => setRemoving(null)}
        title={t("settings.deleteTitle", { name: removing?.name ?? "" })}
        description={t("settings.workspace.deleteHint")}
        confirmLabel={t("common.delete")}
        confirmText={removing?.name}
        onConfirm={() => remove.mutateAsync(removing?.id ?? "")}
      />
    </SettingsPage>
  );
}

function Members({ id }: { id: string }) {
  const workspace = useAdminWorkspace(id);
  return (
    <Loaded query={workspace} skeleton={<MembersSkeleton />}>
      {(data) => <MemberList workspace={data} />}
    </Loaded>
  );
}

function MemberList({ workspace }: { workspace: AdminWorkspaceDetail }) {
  const set = useAdminSetMember(workspace.id);
  const users = useAdminUsers("").data ?? [];
  const [userId, setUserId] = useState("");
  const [role, setRole] = useState<WorkspaceRole>("member");
  const [removing, setRemoving] = useState<{ id: string; name: string } | null>(null);
  // The names of an agent's programs come along with the agent.
  const others = users.filter(
    (user) =>
      user.program_of === null && !workspace.members.some((member) => member.user.id === user.id),
  );
  const kind = others.find((user) => user.id === userId)?.kind;
  const roles = roleOptions(kind);

  return (
    <div className="grid grid-cols-1 gap-6">
      <Rows
        items={workspace.members}
        rowKey={(member) => member.user.id}
        empty={{ title: t("common.noResults") }}
      >
        {(member) => (
          <>
            <RowText
              title={<PersonName user={member.user} />}
              meta={
                member.user.kind === "agent"
                  ? isRunnerAgent(member.user)
                    ? t("common.agent")
                    : t("common.program")
                  : member.user.email
              }
            />
            <RoleChoice
              label={t("settings.members.roleFor", { name: personName(member.user) })}
              value={member.role}
              options={roleOptions(member.user.kind)}
              onChange={(next) =>
                set.mutate({ userId: member.user.id, role: next as WorkspaceRole })
              }
            />
            <IconButton
              edge="end"
              className="text-muted-foreground"
              label={t("settings.removeItem", { name: personName(member.user) })}
              onClick={() => setRemoving(member.user)}
            >
              <Trash2 aria-hidden="true" />
            </IconButton>
          </>
        )}
      </Rows>
      <Form
        inline
        onSubmit={async () => {
          await set.mutateAsync({ userId, role });
          setUserId("");
        }}
        submitLabel={t("settings.workspaces.addMember")}
        pending={set.isPending}
        error={set.error}
        disabled={!userId}
      >
        <SelectField
          label={t("settings.workspaces.personOrAgent")}
          value={userId}
          onChange={(next) => {
            setUserId(next);
            if (others.find((user) => user.id === next)?.kind === "agent") setRole("member");
          }}
          options={[
            { value: "", label: t("common.none") },
            ...others.map((user) => ({
              value: user.id,
              label:
                user.kind === "agent"
                  ? `${personName(user)} · ${isProgramAgent(user) ? t("common.program") : t("common.agent")}`
                  : user.name,
            })),
          ]}
        />
        <SelectField
          label={t("settings.role")}
          value={role}
          options={roles}
          onChange={(next) => setRole(next as WorkspaceRole)}
        />
      </Form>
      {workspace.projects.length > 0 && (
        <Section title={t("common.nav.projects")}>
          <Rows items={workspace.projects} rowKey={(project) => project.id} empty={{ title: "" }}>
            {(project) => (
              <>
                <span className="min-w-16 shrink-0 text-muted-foreground text-xs tabular-nums">
                  {project.key}
                </span>
                <span className="min-w-0 flex-1 truncate">{project.name}</span>
              </>
            )}
          </Rows>
        </Section>
      )}
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={() => setRemoving(null)}
        title={t("settings.members.removeTitle", { name: removing?.name ?? "" })}
        description={t("settings.members.removeHint")}
        confirmLabel={t("settings.remove")}
        onConfirm={() => set.mutateAsync({ userId: removing?.id ?? "", role: null })}
      />
    </div>
  );
}
