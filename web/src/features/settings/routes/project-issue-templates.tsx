import { t } from "@/i18n";
import { SettingsPage } from "../settings-page";

export default function ProjectIssueTemplatesRoute() {
  return (
    <SettingsPage title={t("settings.page.issueTemplates")}>
      <p className="text-muted-foreground">{t("settings.issueTemplates.empty")}</p>
    </SettingsPage>
  );
}
