import { useOverview } from "@/api/admin";
import { t } from "@/i18n";
import { formatBytes, formatNumber } from "@/lib/format";
import { Facts, Loaded } from "../components/layout";
import { counts } from "../components/measures";
import { SettingsPage } from "../settings-page";
import { OverviewSkeleton } from "../skeletons";

export default function AdminOverviewRoute() {
  const overview = useOverview();
  return (
    <SettingsPage title={t("settings.page.overview")}>
      <Loaded query={overview} skeleton={<OverviewSkeleton />}>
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
