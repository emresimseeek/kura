import { Pencil, Plus } from "lucide-react";
import { useState } from "react";
import { useAccount } from "@/api/account";
import {
  useAdminUsers,
  useCreateUser,
  useDeleteUser,
  useResetLink,
  useUpdateUser,
} from "@/api/admin";
import type { AdminUser } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { Actions } from "@/components/layout";
import { PersonName } from "@/components/person-name";
import { SearchField } from "@/components/search-field";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { DialogBody } from "@/components/ui/dialog";
import { UserAvatar } from "@/components/user-avatar";
import { useDebounced } from "@/hooks/use-debounced";
import { t } from "@/i18n";
import { formatRelative } from "@/lib/format";
import { isProgramAgent, isRunnerAgent, personName } from "@/lib/person";
import { UserAccess } from "../admin/user-access";
import { AgentKeysLink } from "../components/agents";
import { AgentsHint } from "../components/agents-hint";
import { CheckRow, CopyField, DoneFooter, Form, Modal } from "../components/form";
import { Loaded, Rows, RowText } from "../components/layout";
import { SettingsPage } from "../settings-page";
import { UsersSkeleton } from "../skeletons";

export default function AdminUsersRoute() {
  const [search, setSearch] = useState("");
  const users = useAdminUsers(useDebounced(search.trim(), 300));
  const [editing, setEditing] = useState<AdminUser | "new" | null>(null);
  const account = useAccount();
  // What was changed in the dialog shows there too, unless the search no longer finds the user.
  const current =
    editing === "new" ? null : (users.data?.find((user) => user.id === editing?.id) ?? editing);

  return (
    <SettingsPage
      title={t("settings.page.users")}
      description={<AgentsHint />}
      actions={
        <Button onClick={() => setEditing("new")}>
          <Plus aria-hidden="true" className="bar-icon" />
          {t("settings.users.create")}
        </Button>
      }
    >
      <div className="grid grid-cols-1 gap-4">
        <SearchField label={t("settings.users.search")} value={search} onChange={setSearch} />
        <Loaded query={users} skeleton={<UsersSkeleton />}>
          {(data) => (
            <Rows items={data} rowKey={(user) => user.id} empty={{ title: t("common.noResults") }}>
              {(user) => (
                <>
                  <UserAvatar user={user} size="sm" decorative />
                  <RowText
                    title={<PersonName user={user} />}
                    meta={[
                      user.email,
                      user.kind === "agent" && kindOf(user, agentOf(user, data)),
                      user.is_admin && t("settings.users.admin"),
                      user.disabled_at !== null && t("settings.users.disabled"),
                      user.last_seen_at &&
                        t("settings.security.lastSeen", {
                          time: formatRelative(user.last_seen_at),
                        }),
                    ]
                      .filter(Boolean)
                      .join(" · ")}
                  />
                  <Actions className="text-muted-foreground">
                    {user.owner_id === account.id && !user.program_of && isProgramAgent(user) && (
                      <AgentKeysLink agent={user} />
                    )}
                    <IconButton
                      label={t("settings.users.manage", { name: personName(user) })}
                      onClick={() => setEditing(user)}
                    >
                      <Pencil aria-hidden="true" />
                    </IconButton>
                  </Actions>
                </>
              )}
            </Rows>
          )}
        </Loaded>
      </div>
      <Modal
        open={editing !== null}
        onOpenChange={() => setEditing(null)}
        title={editing === "new" ? t("settings.users.create") : current ? personName(current) : ""}
        className="sm:max-w-lg"
      >
        {editing === "new" ? (
          <NewUser onDone={() => setEditing(null)} />
        ) : (
          current && (
            <DialogBody>
              <EditUser
                user={current}
                agent={agentOf(current, users.data)}
                onDone={() => setEditing(null)}
              />
            </DialogBody>
          )
        )}
      </Modal>
    </SettingsPage>
  );
}

/** The agent that a name belongs to, unless the search leaves it out. */
const agentOf = (user: AdminUser, users: AdminUser[] = []) =>
  users.find((other) => other.id === user.program_of);

const kindOf = (user: AdminUser, agent?: AdminUser) => {
  if (user.program_of === null) {
    return isRunnerAgent(user) ? t("common.agent") : t("common.program");
  }
  return agent ? t("settings.users.programOf", { agent: agent.name }) : t("settings.users.program");
};

function NewUser({ onDone }: { onDone: () => void }) {
  const create = useCreateUser();
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [admin, setAdmin] = useState(false);

  if (create.data) {
    return (
      <div className="grid gap-4">
        <p>{t("settings.users.link")}</p>
        <CopyField label={t("settings.users.reset")} value={create.data.url} once />
        <DoneFooter onDone={onDone} />
      </div>
    );
  }
  return (
    <Form
      onSubmit={() => create.mutateAsync({ name, email, is_admin: admin })}
      submitLabel={t("settings.users.create")}
      pending={create.isPending}
      error={create.error}
    >
      <TextField
        label={t("settings.name")}
        required
        autoComplete="off"
        value={name}
        onChange={(event) => setName(event.target.value)}
      />
      <TextField
        label={t("settings.email")}
        type="email"
        required
        autoComplete="off"
        value={email}
        onChange={(event) => setEmail(event.target.value)}
      />
      <CheckRow label={t("settings.users.admin")} checked={admin} onChange={setAdmin} />
    </Form>
  );
}

function EditUser({
  user,
  agent,
  onDone,
}: {
  user: AdminUser;
  /** Of a name, see agentOf. */
  agent?: AdminUser;
  onDone: () => void;
}) {
  const account = useAccount();
  const update = useUpdateUser();
  const remove = useDeleteUser();
  const reset = useResetLink();
  const [name, setName] = useState(user.name);
  const [email, setEmail] = useState(user.email ?? "");
  const [admin, setAdmin] = useState(user.is_admin);
  const [verified, setVerified] = useState(user.email_verified);
  const [asking, setAsking] = useState<"disable" | "delete" | null>(null);
  const human = user.kind === "human";
  // The name of a program has no keys of its own, and is disabled with its agent.
  const isName = user.program_of !== null;
  const disabled = user.disabled_at !== null;

  return (
    <div className="grid grid-cols-1 gap-6">
      <Form
        inline
        onSubmit={async () => {
          await update.mutateAsync({
            id: user.id,
            name,
            ...(human && { email, is_admin: admin, email_verified: verified }),
          });
          onDone();
        }}
        submitLabel={t("settings.users.save")}
        pending={update.isPending}
        error={update.error}
      >
        <TextField
          label={t("settings.name")}
          required
          value={name}
          onChange={(event) => setName(event.target.value)}
        />
        {human && (
          <>
            <TextField
              label={t("settings.email")}
              type="email"
              required
              value={email}
              onChange={(event) => setEmail(event.target.value)}
            />
            <CheckRow label={t("settings.users.admin")} checked={admin} onChange={setAdmin} />
            <CheckRow
              label={t("settings.users.verified")}
              checked={verified}
              onChange={setVerified}
            />
          </>
        )}
      </Form>
      {(human || user.avatar_file_id) && (
        <div className="grid grid-cols-1 gap-4">
          <div className="flex flex-wrap gap-2">
            {human && (
              <Button
                variant="outline"
                pending={reset.isPending}
                onClick={() => reset.mutate(user.id)}
              >
                {t("settings.users.reset")}
              </Button>
            )}
            {user.avatar_file_id && (
              <Button
                variant="outline"
                pending={update.isPending && update.variables.avatar_file_id === ""}
                onClick={() => update.mutate({ id: user.id, avatar_file_id: "" })}
              >
                {t("settings.users.removeAvatar")}
              </Button>
            )}
          </div>
          {reset.data && (
            <>
              <p>{t("settings.users.link")}</p>
              <CopyField label={t("settings.users.reset")} value={reset.data.url} once />
            </>
          )}
          <FormError error={reset.error} />
        </div>
      )}
      {!isName && <UserAccess user={user} />}
      {user.id !== account.id && (
        <div className="flex flex-wrap gap-2">
          {!isName && (
            <Button
              variant="outline"
              pending={disabled && update.isPending && update.variables.disabled === false}
              onClick={() =>
                disabled
                  ? update.mutate({ id: user.id, disabled: false }, { onSuccess: onDone })
                  : setAsking("disable")
              }
            >
              {disabled ? t("settings.users.enable") : t("settings.users.disable")}
            </Button>
          )}
          <Button variant="outline" onClick={() => setAsking("delete")}>
            {t("common.delete")}
          </Button>
        </div>
      )}
      <ConfirmDialog
        open={asking === "disable"}
        onOpenChange={() => setAsking(null)}
        title={t("settings.users.disableTitle", { name: personName(user) })}
        description={t("settings.users.disableHint")}
        confirmLabel={t("settings.users.disable")}
        onConfirm={async () => {
          await update.mutateAsync({ id: user.id, disabled: true });
          onDone();
        }}
      />
      <ConfirmDialog
        open={asking === "delete"}
        onOpenChange={() => setAsking(null)}
        title={t("settings.deleteTitle", { name: personName(user) })}
        description={
          !isName
            ? t("settings.users.deleteHint")
            : agent
              ? t("settings.users.deleteNameHint", { agent: agent.name })
              : t("settings.users.deleteNameHintUnknown")
        }
        confirmLabel={t("common.delete")}
        confirmText={user.name}
        onConfirm={async () => {
          await remove.mutateAsync(user.id);
          onDone();
        }}
      />
    </div>
  );
}
