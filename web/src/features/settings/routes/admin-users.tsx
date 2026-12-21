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
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { useDebounced } from "@/hooks/use-debounced";
import { t } from "@/i18n";
import { formatDateTime } from "@/lib/format";
import { UserAccess } from "../admin/user-access";
import { CheckRow, CopyField, Form, Modal } from "../components/form";
import { Loaded, Rows, RowText } from "../components/layout";
import { SettingsPage } from "../settings-page";

export default function AdminUsersRoute() {
  const [search, setSearch] = useState("");
  const users = useAdminUsers(useDebounced(search.trim(), 300));
  const [editing, setEditing] = useState<AdminUser | "new" | null>(null);
  // What was changed in the dialog shows there too, unless the search no longer finds the user.
  const current =
    editing === "new" ? null : (users.data?.find((user) => user.id === editing?.id) ?? editing);

  return (
    <SettingsPage
      title={t("settings.page.users")}
      actions={<Button onClick={() => setEditing("new")}>{t("settings.users.create")}</Button>}
    >
      <TextField
        label={t("settings.users.search")}
        type="search"
        className="mb-4 max-w-xs"
        value={search}
        onChange={(event) => setSearch(event.target.value)}
      />
      <Loaded query={users}>
        {(data) => (
          <Rows items={data} rowKey={(user) => user.id} empty={{ title: t("common.noResults") }}>
            {(user) => (
              <>
                <UserAvatar user={user} decorative />
                <RowText
                  title={user.name}
                  meta={[
                    user.email,
                    user.kind === "agent" && t("common.agent"),
                    user.is_admin && t("settings.users.admin"),
                    user.disabled_at !== null && t("settings.users.disabled"),
                    user.last_seen_at &&
                      `${t("settings.users.lastSeen")}: ${formatDateTime(user.last_seen_at)}`,
                  ]
                    .filter(Boolean)
                    .join(" · ")}
                />
                <Button
                  variant="ghost"
                  size="sm"
                  aria-label={t("settings.users.manage", { name: user.name })}
                  onClick={() => setEditing(user)}
                >
                  {t("settings.users.edit")}
                </Button>
              </>
            )}
          </Rows>
        )}
      </Loaded>
      <Modal
        open={editing !== null}
        onOpenChange={() => setEditing(null)}
        title={editing === "new" ? t("settings.users.create") : (current?.name ?? "")}
        className="sm:max-w-lg"
      >
        {editing === "new" ? (
          <NewUser onDone={() => setEditing(null)} />
        ) : (
          current && <EditUser user={current} onDone={() => setEditing(null)} />
        )}
      </Modal>
    </SettingsPage>
  );
}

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
        <Button onClick={onDone}>{t("settings.done")}</Button>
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

function EditUser({ user, onDone }: { user: AdminUser; onDone: () => void }) {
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
  const disabled = user.disabled_at !== null;

  return (
    <div className="grid gap-4">
      <Form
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
      <div className="flex flex-wrap gap-2">
        {human && (
          <Button variant="outline" pending={reset.isPending} onClick={() => reset.mutate(user.id)}>
            {t("settings.users.reset")}
          </Button>
        )}
        {user.avatar_file_id && (
          <Button
            variant="outline"
            onClick={() => update.mutate({ id: user.id, avatar_file_id: "" })}
          >
            {t("settings.users.removeAvatar")}
          </Button>
        )}
        {user.id !== account.id && (
          <>
            <Button
              variant="outline"
              onClick={() =>
                disabled
                  ? update.mutate({ id: user.id, disabled: false }, { onSuccess: onDone })
                  : setAsking("disable")
              }
            >
              {disabled ? t("settings.users.enable") : t("settings.users.disable")}
            </Button>
            <Button variant="destructive" onClick={() => setAsking("delete")}>
              {t("common.delete")}
            </Button>
          </>
        )}
      </div>
      {reset.data && (
        <>
          <p>{t("settings.users.link")}</p>
          <CopyField label={t("settings.users.reset")} value={reset.data.url} once />
        </>
      )}
      <FormError error={reset.error} />
      <UserAccess user={user} />
      <ConfirmDialog
        open={asking === "disable"}
        onOpenChange={() => setAsking(null)}
        title={t("settings.users.disableTitle", { name: user.name })}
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
        title={t("settings.deleteTitle", { name: user.name })}
        description={t("settings.users.deleteHint")}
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
