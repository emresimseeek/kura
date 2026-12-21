import { Placeholder } from "@/components/placeholder";
import { t } from "@/i18n";
import { SettingsPage } from "../settings-page";

export default function ProjectWorkflowRoute() {
  return (
    <SettingsPage title={t("settings.page.workflow")}>
      <Placeholder />
    </SettingsPage>
  );
}
