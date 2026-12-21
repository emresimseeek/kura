import { Placeholder } from "@/components/placeholder";
import { TopBar } from "@/features/shell";
import { t } from "@/i18n";

export default function BacklogRoute() {
  return (
    <>
      <TopBar title={t("common.nav.backlog")} />
      <Placeholder />
    </>
  );
}
