import { useState } from "react";
import { useAdminSettings, useSaveAdminSettings, useSystem } from "@/api/admin";
import { useInstance } from "@/api/instance";
import type { AdminSettings, WorkspaceCreation } from "@/api/types";
import { TextField } from "@/components/text-field";
import { FieldGroup } from "@/components/ui/field";
import { t } from "@/i18n";
import { Form, SelectField, SwitchRow } from "../components/form";
import { Loaded } from "../components/layout";
import { SettingsPage } from "../settings-page";

export default function AdminSettingsRoute() {
  const settings = useAdminSettings();
  return (
    <SettingsPage title={t("settings.page.settings")}>
      <Loaded query={settings}>{(data) => <Fields settings={data} />}</Loaded>
    </SettingsPage>
  );
}

function Fields({ settings }: { settings: AdminSettings }) {
  const save = useSaveAdminSettings();
  const email = useInstance().data?.email ?? false;
  // Which providers the server has credentials for. A switched-on one is configured too.
  const configured = useSystem().data?.sign_in;
  const [draft, setDraft] = useState(settings);
  const change = (next: Partial<AdminSettings>) => {
    save.reset();
    setDraft({ ...draft, ...next });
  };

  return (
    <div className="max-w-md">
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
          <SwitchRow
            label={t("settings.instance.openSignUp")}
            checked={draft.registration === "open"}
            onChange={(open) => change({ registration: open ? "open" : "closed" })}
          />
          <SwitchRow
            label={t("settings.instance.google")}
            description={configured?.google ? undefined : t("settings.instance.notConfigured")}
            checked={draft.google}
            onChange={(google) => change({ google })}
          />
          <SwitchRow
            label={t("settings.instance.github")}
            description={configured?.github ? undefined : t("settings.instance.notConfigured")}
            checked={draft.github}
            onChange={(github) => change({ github })}
          />
          <SwitchRow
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
        </FieldGroup>
        {save.isSuccess && <p role="status">{t("settings.saved")}</p>}
      </Form>
    </div>
  );
}
