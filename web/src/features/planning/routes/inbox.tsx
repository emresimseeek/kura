import { Placeholder } from "@/components/placeholder";
import { TopBar } from "@/features/shell";
import { t } from "@/i18n";

export default function InboxRoute() {
  return (
    <>
      <TopBar title={t("common.nav.inbox")} />
      <Placeholder />
    </>
  );
}
