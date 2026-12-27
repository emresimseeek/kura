import { useRef, useState } from "react";
import {
  useAccount,
  useAnswerInvitation,
  useDeleteAccount,
  useOwnInvitations,
  useRemoveAvatar,
  useResendVerification,
  useUpdateAccount,
  useUploadAvatar,
} from "@/api/account";
import { useInstance } from "@/api/instance";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { FormError } from "@/components/error-state";
import { Actions, Section } from "@/components/layout";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { t } from "@/i18n";
import { Form } from "../components/form";
import { Row, RowText, rowsClass } from "../components/layout";
import { SettingsPage } from "../settings-page";

export default function ProfileRoute() {
  return (
    <SettingsPage title={t("settings.page.profile")}>
      <Invitations />
      <div className="grid gap-4">
        <Avatar />
        <Details />
      </div>
      <DeleteAccount />
    </SettingsPage>
  );
}

function Invitations() {
  const invitations = useOwnInvitations();
  const answer = useAnswerInvitation();
  if (!invitations.data?.length) return null;
  return (
    <Section title={t("settings.profile.invitations")}>
      <FormError error={answer.error} />
      <ul className={rowsClass}>
        {invitations.data.map((invitation) => (
          <Row key={invitation.id}>
            <RowText
              title={invitation.workspace_name}
              meta={t("settings.profile.invitedBy", {
                role: t(`common.role.${invitation.role}`),
                name: invitation.invited_by_name || t("common.unknownUser"),
              })}
            />
            <Actions>
              <Button
                variant="outline"
                size="sm"
                pending={
                  answer.isPending &&
                  answer.variables.id === invitation.id &&
                  answer.variables.accept
                }
                disabled={answer.isPending}
                onClick={() => answer.mutate({ id: invitation.id, accept: true })}
              >
                {t("settings.profile.accept")}
              </Button>
              <Button
                variant="ghost"
                size="sm"
                pending={
                  answer.isPending &&
                  answer.variables.id === invitation.id &&
                  !answer.variables.accept
                }
                disabled={answer.isPending}
                onClick={() => answer.mutate({ id: invitation.id, accept: false })}
              >
                {t("settings.profile.decline")}
              </Button>
            </Actions>
          </Row>
        ))}
      </ul>
    </Section>
  );
}

function Avatar() {
  const account = useAccount();
  const upload = useUploadAvatar();
  const remove = useRemoveAvatar();
  const input = useRef<HTMLInputElement>(null);
  return (
    // Looks like the fields below it.
    <fieldset className="grid gap-2">
      <legend className="mb-2 font-medium">{t("settings.profile.avatar")}</legend>
      <div className="flex flex-wrap items-center gap-3">
        <UserAvatar user={account} size="xl" decorative />
        <input
          ref={input}
          type="file"
          accept="image/png,image/jpeg,image/gif,image/webp,image/avif"
          className="hidden"
          onChange={(event) => {
            const file = event.target.files?.[0];
            if (file) upload.mutate(file);
            event.target.value = "";
          }}
        />
        <Button variant="outline" pending={upload.isPending} onClick={() => input.current?.click()}>
          {t("settings.profile.upload")}
        </Button>
        {account.avatar_file_id && (
          <Button variant="ghost" pending={remove.isPending} onClick={() => remove.mutate()}>
            {t("settings.profile.removeAvatar")}
          </Button>
        )}
      </div>
      <FormError error={upload.error ?? remove.error} />
    </fieldset>
  );
}

function Details() {
  const account = useAccount();
  const instance = useInstance().data;
  const update = useUpdateAccount();
  const resend = useResendVerification();
  const [name, setName] = useState(account.name);
  const [email, setEmail] = useState(account.email ?? "");
  const [password, setPassword] = useState("");
  const newEmail = email.trim().toLowerCase() !== (account.email ?? "").toLowerCase();

  const save = async () => {
    const saved = await update.mutateAsync({
      name,
      ...(newEmail && { email, password: password || undefined }),
    });
    setPassword("");
    // A new address takes effect once it is confirmed. Until then the note below names it.
    setEmail(saved.email ?? "");
  };

  return (
    <>
      <Form
        inline
        onSubmit={save}
        submitLabel={t("settings.profile.saveName")}
        pending={update.isPending}
        error={update.error}
      >
        <TextField
          label={t("settings.name")}
          autoComplete="name"
          required
          value={name}
          onChange={(event) => setName(event.target.value)}
        />
        <TextField
          label={t("settings.email")}
          type="email"
          autoComplete="email"
          required
          value={email}
          onChange={(event) => setEmail(event.target.value)}
        />
        {newEmail && account.has_password && (
          <TextField
            label={t("settings.profile.passwordToChange")}
            type="password"
            autoComplete="current-password"
            required
            value={password}
            onChange={(event) => setPassword(event.target.value)}
          />
        )}
      </Form>
      {account.pending_email && (
        <p role="status" className="text-muted-foreground">
          {t("settings.profile.pending", { email: account.pending_email })}
        </p>
      )}
      {instance?.email && (!account.email_verified || account.pending_email) && (
        <div className="flex flex-wrap items-center gap-2">
          {!account.email_verified && (
            <span className="text-muted-foreground">{t("settings.profile.unverified")}</span>
          )}
          {resend.isSuccess ? (
            <span role="status">{t("settings.profile.sent")}</span>
          ) : (
            <Button
              variant="outline"
              size="sm"
              pending={resend.isPending}
              onClick={() => resend.mutate()}
            >
              {t("settings.profile.resend")}
            </Button>
          )}
          <FormError error={resend.error} />
        </div>
      )}
    </>
  );
}

function DeleteAccount() {
  const account = useAccount();
  const remove = useDeleteAccount();
  const [open, setOpen] = useState(false);
  const [password, setPassword] = useState("");
  return (
    <Section title={t("settings.profile.delete")} description={t("settings.profile.deleteHint")}>
      <Button variant="outline" onClick={() => setOpen(true)}>
        {t("settings.profile.delete")}
      </Button>
      <ConfirmDialog
        open={open}
        onOpenChange={(next) => {
          setOpen(next);
          setPassword("");
        }}
        title={t("settings.profile.delete")}
        description={t("settings.profile.deleteHint")}
        confirmLabel={t("settings.profile.delete")}
        confirmText={account.has_password ? undefined : account.name}
        onConfirm={() => remove.mutateAsync(password)}
      >
        {account.has_password && (
          <TextField
            label={t("settings.security.current")}
            type="password"
            autoComplete="current-password"
            required
            value={password}
            onChange={(event) => setPassword(event.target.value)}
          />
        )}
      </ConfirmDialog>
    </Section>
  );
}
