import { useState } from "react";
import { useAdminSettings, useSaveAdminSettings } from "@/api/admin";
import { useInstance, useProviderName } from "@/api/instance";
import type { AdminSettings, WorkspaceCreation } from "@/api/types";
import { TextField } from "@/components/text-field";
import { FieldGroup } from "@/components/ui/field";
import { t } from "@/i18n";
import { CheckRow, Form, SelectField } from "../components/form";
import { Loaded } from "../components/layout";
import { SettingsPage } from "../settings-page";
import { InstanceSkeleton } from "../skeletons";

export default function AdminSettingsRoute() {
  const settings = useAdminSettings();
  return (
    <SettingsPage title={t("settings.page.settings")}>
      <Loaded query={settings} skeleton={<InstanceSkeleton />}>
        {(data) => <Fields settings={data} />}
      </Loaded>
    </SettingsPage>
  );
}

function Fields({ settings }: { settings: AdminSettings }) {
  const save = useSaveAdminSettings();
  const email = useInstance().data?.email ?? false;
  const name = useProviderName()("oidc");
  const [draft, setDraft] = useState(settings);
  const change = (next: Partial<AdminSettings>) => {
    save.reset();
    setDraft({ ...draft, ...next });
  };

  return (
    <Form
      inline
      onSubmit={() => save.mutateAsync(draft)}
      submitLabel={t("settings.instance.save")}
      pending={save.isPending}
      error={save.error}
    >
      <FieldGroup>
        <TextField
          label={t("settings.instance.name")}
          description={t("settings.instance.nameHint")}
          maxLength={80}
          value={draft.name}
          onChange={(event) => change({ name: event.target.value })}
        />
        <CheckRow
          label={t("settings.instance.openSignUp")}
          checked={draft.registration === "open"}
          onChange={(open) => change({ registration: open ? "open" : "closed" })}
        />
        <CheckRow
          label={t("settings.instance.google")}
          description={t("settings.instance.providerHint")}
          checked={draft.google}
          onChange={(google) => change({ google })}
        />
        <CheckRow
          label={t("settings.instance.github")}
          description={t("settings.instance.providerHint")}
          checked={draft.github}
          onChange={(github) => change({ github })}
        />
        <CheckRow
          label={t("settings.instance.oidc", { name })}
          description={t("settings.instance.oidcHint")}
          checked={draft.oidc}
          onChange={(oidc) => change({ oidc })}
        />
        {draft.oidc && (
          <CheckRow
            label={t("settings.instance.oidcJoin", { name })}
            description={t("settings.instance.oidcJoinHint")}
            checked={draft.oidc_join}
            onChange={(oidc_join) => change({ oidc_join })}
          />
        )}
        <CheckRow
          label={t("settings.instance.verify")}
          description={email ? undefined : t("settings.notifications.noEmail")}
          disabled={!email && !draft.require_email_verification}
          checked={draft.require_email_verification}
          onChange={(require_email_verification) => change({ require_email_verification })}
        />
        <SelectField
          label={t("settings.instance.creation")}
          value={draft.workspace_creation}
          options={(["everyone", "admins"] as const).map((value) => ({
            value,
            label: t(`settings.instance.${value}`),
          }))}
          onChange={(value) => change({ workspace_creation: value as WorkspaceCreation })}
        />
        <CheckRow
          label={t("settings.instance.versionCheck")}
          description={t("settings.instance.versionCheckHint")}
          checked={draft.version_check}
          onChange={(version_check) => change({ version_check })}
        />
      </FieldGroup>
      {save.isSuccess && <p role="status">{t("settings.saved")}</p>}
    </Form>
  );
}
