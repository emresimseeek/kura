import { Hammer } from "lucide-react";
import { EmptyState } from "@/components/empty-state";
import { t } from "@/i18n";

/** Stands in for a screen until it is built. */
export function Placeholder() {
  return (
    <EmptyState
      icon={Hammer}
      title={t("common.placeholder.title")}
      description={t("common.placeholder.description")}
    />
  );
}
