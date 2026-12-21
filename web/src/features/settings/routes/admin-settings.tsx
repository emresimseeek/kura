import { Placeholder } from "@/components/placeholder";
import { t } from "@/i18n";
import { SettingsPage } from "../settings-page";

export default function AdminSettingsRoute() {
  return (
    <SettingsPage title={t("settings.page.settings")}>
      <Placeholder />
    </SettingsPage>
  );
}
