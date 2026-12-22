import type { ReleaseState } from "@/api/types";
import { Badge } from "@/components/ui/badge";
import { t } from "@/i18n";

/** Filled once the version is out, so that the two that matter are told apart at a glance. */
export function ReleaseStateBadge({ state }: { state: ReleaseState }) {
  return (
    <Badge
      variant={state === "released" ? "secondary" : "outline"}
      className={state === "archived" ? "text-muted-foreground" : undefined}
    >
      {t(`planning.release.${state}`)}
    </Badge>
  );
}
