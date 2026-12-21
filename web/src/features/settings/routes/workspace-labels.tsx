import { Placeholder } from "@/components/placeholder";
import { t } from "@/i18n";
import { SettingsPage } from "../settings-page";

export default function WorkspaceLabelsRoute() {
  return (
    <SettingsPage title={t("settings.page.labels")}>
      <Placeholder />
    </SettingsPage>
  );
}
