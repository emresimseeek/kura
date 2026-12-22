import { t } from "@/i18n";
import { OwnAgents } from "../components/agents";
import { ApiKeys } from "../components/api-keys";
import { SettingsPage } from "../settings-page";

export default function ApiKeysRoute() {
  return (
    <SettingsPage title={t("settings.page.apiKeys")}>
      <ApiKeys />
      <OwnAgents />
    </SettingsPage>
  );
}
