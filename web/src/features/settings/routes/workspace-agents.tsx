import { Bot } from "lucide-react";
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
import { Choice } from "@/components/choice";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { ApiKeys } from "../components/api-keys";
import { Form, Modal } from "../components/form";
import { Loaded, RowActions, Rows, RowText } from "../components/layout";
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
            }}
          >
            {(member) => {
              const own = member.user.owner_id === account.id;
              const manage = own || access.manage;
              return (
                <>
                  <UserAvatar user={member.user} decorative />
                  <RowText
                    title={member.user.name}
                    meta={data.find((item) => item.user.id === member.user.owner_id)?.user.name}
                  />
                  <RowActions>
                    {own && (
                      <>
                        <Button variant="ghost" size="sm" onClick={() => setKeysOf(member)}>
                          {t("settings.agents.keys")}
                        </Button>
                        <Button variant="ghost" size="sm" onClick={() => setNaming(member)}>
                          {t("settings.rename")}
                        </Button>
                      </>
                    )}
                    {manage ? (
                      <>
                        <Choice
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
                        <Button variant="ghost" size="sm" onClick={() => setRemoving(member)}>
                          {t("settings.remove")}
                        </Button>
                      </>
                    ) : (
                      <span className="text-muted-foreground">
                        {t(`common.role.${member.role}`)}
                      </span>
                    )}
                  </RowActions>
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
