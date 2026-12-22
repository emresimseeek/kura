import { Building2 } from "lucide-react";
import { useState } from "react";
import {
  useAdminDeleteWorkspace,
  useAdminSetMember,
  useAdminUsers,
  useAdminWorkspace,
  useAdminWorkspaces,
} from "@/api/admin";
import type { AdminWorkspace, AdminWorkspaceDetail, UserKind, WorkspaceRole } from "@/api/types";
import { Choice } from "@/components/choice";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { Form, Modal, SelectField } from "../components/form";
import { Loaded, RowActions, Rows, RowText } from "../components/layout";
import { SettingsPage } from "../settings-page";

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
    <SettingsPage title={t("settings.page.workspaces")}>
      <Loaded query={workspaces}>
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
                        workspace.owners.map((owner) => owner.name).join(", ") || t("common.none"),
                    },
                  )}`}
                />
                <Button variant="ghost" size="sm" onClick={() => setOpen(workspace)}>
                  {t("settings.page.members")}
                </Button>
                <Button variant="ghost" size="sm" onClick={() => setRemoving(workspace)}>
                  {t("common.delete")}
                </Button>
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
        {open && <Members id={open.id} />}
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
  return <Loaded query={workspace}>{(data) => <MemberList workspace={data} />}</Loaded>;
}

function MemberList({ workspace }: { workspace: AdminWorkspaceDetail }) {
  const set = useAdminSetMember(workspace.id);
  const users = useAdminUsers("").data ?? [];
  const [userId, setUserId] = useState("");
  const [role, setRole] = useState<WorkspaceRole>("member");
  const [removing, setRemoving] = useState<{ id: string; name: string } | null>(null);
  const others = users.filter(
    (user) =>
      user.kind === "human" && !workspace.members.some((member) => member.user.id === user.id),
  );

  return (
    <div className="grid gap-4">
      <Rows
        items={workspace.members}
        rowKey={(member) => member.user.id}
        empty={{ title: t("common.noResults") }}
      >
        {(member) => (
          <>
            <RowText title={member.user.name} meta={member.user.email} />
            <RowActions>
              <Choice
                label={t("settings.members.roleFor", { name: member.user.name })}
                value={member.role}
                options={roleOptions(member.user.kind)}
                onChange={(next) =>
                  set.mutate({ userId: member.user.id, role: next as WorkspaceRole })
                }
              />
              <Button variant="ghost" size="sm" onClick={() => setRemoving(member.user)}>
                {t("settings.remove")}
              </Button>
            </RowActions>
          </>
        )}
      </Rows>
      <Form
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
          label={t("settings.access.person")}
          value={userId}
          onChange={setUserId}
          options={[
            { value: "", label: t("common.none") },
            ...others.map((user) => ({ value: user.id, label: user.name })),
          ]}
        />
        <SelectField
          label={t("settings.role")}
          value={role}
          options={roleOptions()}
          onChange={(next) => setRole(next as WorkspaceRole)}
        />
      </Form>
      {workspace.projects.length > 0 && (
        <section>
          <h3 className="mb-1 font-medium">{t("common.nav.projects")}</h3>
          <ul className="divide-y border-y">
            {workspace.projects.map((project) => (
              <li key={project.id} className="flex min-h-8 items-center gap-2">
                <span className="min-w-0 flex-1 truncate">{project.name}</span>
                <span className="text-muted-foreground text-xs tabular-nums">{project.key}</span>
              </li>
            ))}
          </ul>
        </section>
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
