import { useWorkspace } from "@/features/shell";
import { TemplateManager } from "@/features/wiki";
import { t } from "@/i18n";
import { SettingsPage } from "../settings-page";

export default function WorkspaceTemplatesRoute() {
  const workspace = useWorkspace();
  return (
    <SettingsPage title={t("settings.page.templates")}>
      <TemplateManager workspaceId={workspace.id} />
    </SettingsPage>
  );
}
