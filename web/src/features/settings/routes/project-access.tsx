import { Placeholder } from "@/components/placeholder";
import { t } from "@/i18n";
import { SettingsPage } from "../settings-page";

export default function ProjectAccessRoute() {
  return (
    <SettingsPage title={t("settings.page.access")}>
      <Placeholder />
    </SettingsPage>
  );
}
