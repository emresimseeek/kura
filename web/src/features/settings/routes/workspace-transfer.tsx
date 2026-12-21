import { TransferPanel } from "@/features/planning";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { SettingsPage } from "../settings-page";

export default function WorkspaceTransferRoute() {
  const workspace = useWorkspace();
  return (
    <SettingsPage title={t("settings.page.transfer")}>
      <TransferPanel workspaceId={workspace.id} />
    </SettingsPage>
  );
}
