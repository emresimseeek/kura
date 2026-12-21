import { useOverview } from "@/api/admin";
import { t } from "@/i18n";
import { formatBytes, formatNumber } from "@/lib/format";
import { Facts, Loaded } from "../components/layout";
import { SettingsPage } from "../settings-page";

export default function AdminOverviewRoute() {
  const overview = useOverview();
  const counts = ["users", "agents", "workspaces", "projects", "issues", "pages"] as const;
  return (
    <SettingsPage title={t("settings.page.overview")}>
      <Loaded query={overview}>
        {(data) => (
          <Facts
            items={[
              ...counts.map((key): [string, string] => [
                t(`settings.admin.${key}`),
                formatNumber(data[key]),
              ]),
              [t("settings.admin.files"), formatBytes(data.files_bytes)],
            ]}
          />
        )}
      </Loaded>
    </SettingsPage>
  );
}
