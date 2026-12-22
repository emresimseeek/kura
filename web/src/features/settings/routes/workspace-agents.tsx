import { Bot, KeyRound, Pencil, Trash2 } from "lucide-react";
import { useState } from "react";
import { useAccount } from "@/api/account";
import {
  useCreateAgent,
  useMembers,
  useRemoveMember,
  useRenameAgent,
  useUpdateMember,
  useWorkspaceAccess,
} from "@/api/members";
import type { Member, WorkspaceRole } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Actions } from "@/components/layout";
import { RowMenu } from "@/components/row-menu";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { DropdownMenuItem, DropdownMenuSeparator } from "@/components/ui/dropdown-menu";
import { UserAvatar } from "@/components/user-avatar";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { ApiKeys } from "../components/api-keys";
import { Form, Modal } from "../components/form";
import { Loaded, Rows, RowText } from "../components/layout";
import { RoleChoice } from "../components/role";
import { SettingsPage } from "../settings-page";

export default function WorkspaceAgentsRoute() {
  const workspace = useWorkspace();
  const account = useAccount();
  const members = useMembers(workspace.id);
  const update = useUpdateMember(workspace.id);
  const remove = useRemoveMember(workspace.id);
  const [naming, setNaming] = useState<Member | "new" | null>(null);
  const [keysOf, setKeysOf] = useState<Member | null>(null);
  const [removing, setRemoving] = useState<Member | null>(null);
  const access = useWorkspaceAccess(workspace);
  const create = access.writeShared && (
    <Button onClick={() => setNaming("new")}>{t("settings.agents.create")}</Button>
  );

  return (
    <SettingsPage title={t("settings.page.agents")} actions={create}>
      <Loaded query={members}>
        {(data) => (
          <Rows
            items={data.filter((member) => member.user.kind === "agent")}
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
          >
            {(member) => {
              const own = member.user.owner_id === account.id;
              const manage = own || access.manage;
              return (
                <>
                  <UserAvatar user={member.user} size="sm" decorative />
                  <RowText
                    title={member.user.name}
                    meta={data.find((item) => item.user.id === member.user.owner_id)?.user.name}
                  />
                  {manage ? (
                    <Actions className="text-muted-foreground">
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
                      <RowMenu label={t("settings.actionsFor", { name: member.user.name })}>
                        {own && (
                          <>
                            <DropdownMenuItem onSelect={() => setKeysOf(member)}>
                              <KeyRound aria-hidden="true" />
                              {t("settings.agents.keys")}
                            </DropdownMenuItem>
                            <DropdownMenuItem onSelect={() => setNaming(member)}>
                              <Pencil aria-hidden="true" />
                              {t("settings.rename")}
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
      <Modal
        open={naming !== null}
        onOpenChange={() => setNaming(null)}
        title={naming === "new" ? t("settings.agents.create") : t("settings.rename")}
      >
        {naming && (
          <NameForm agent={naming === "new" ? null : naming} onDone={() => setNaming(null)} />
        )}
      </Modal>
      <Modal
        open={keysOf !== null}
        onOpenChange={() => setKeysOf(null)}
        title={t("settings.agents.keysOf", { name: keysOf?.user.name ?? "" })}
        className="sm:max-w-lg"
      >
        {keysOf && <ApiKeys userId={keysOf.user.id} />}
      </Modal>
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={() => setRemoving(null)}
        title={t("settings.members.removeTitle", { name: removing?.user.name ?? "" })}
        description={t("settings.agents.removeHint")}
        confirmLabel={t("settings.remove")}
        onConfirm={() => remove.mutateAsync(removing?.user.id ?? "")}
      />
    </SettingsPage>
  );
}

function NameForm({ agent, onDone }: { agent: Member | null; onDone: () => void }) {
  const workspace = useWorkspace();
  const create = useCreateAgent(workspace.id);
  const rename = useRenameAgent(workspace.id);
  const [name, setName] = useState(agent?.user.name ?? "");
  return (
    <Form
      onSubmit={async () => {
        if (agent) await rename.mutateAsync({ id: agent.user.id, name });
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
