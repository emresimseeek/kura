import { Placeholder } from "@/components/placeholder";
import { TopBar } from "@/features/shell";
import { t } from "@/i18n";

export default function MyIssuesRoute() {
  return (
    <>
      <TopBar title={t("common.nav.myIssues")} />
      <Placeholder />
    </>
  );
}
