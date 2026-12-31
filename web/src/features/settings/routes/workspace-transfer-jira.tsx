import { Link, useSearch } from "@tanstack/react-router";
import { JiraImportPage } from "@/features/jira-import";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { SettingsPage } from "../settings-page";

export default function WorkspaceTransferJiraRoute() {
  const workspace = useWorkspace();
  const { import: importId, connection: connectionId } = useSearch({
    from: "/account/settings/w/$slug/transfer/jira",
  });
  return (
    <SettingsPage
      back
      title={t("imports.jira.title")}
      crumbs={[
        {
          id: "transfer",
          node: (
            <Link to="/settings/w/$slug/transfer" params={{ slug: workspace.slug }}>
              {t("settings.page.transfer")}
            </Link>
          ),
        },
      ]}
    >
      <h1 className="break-words font-semibold text-lg @xl:hidden">{t("imports.jira.title")}</h1>
      <JiraImportPage workspace={workspace} importId={importId} connectionId={connectionId} />
    </SettingsPage>
  );
}
