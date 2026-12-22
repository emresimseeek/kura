import { useState } from "react";
import { useProjectIncomplete, useRequireDates } from "@/api/standards";
import type { ProjectStandard } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { FormError } from "@/components/error-state";
import { useProject } from "@/features/shell";
import { t } from "@/i18n";
import { SwitchRow } from "../components/form";

const asksForDates = ({ fields }: ProjectStandard) =>
  fields.includes("start_date") && fields.includes("due_date");

const asksForSomething = ({ fields, sections }: ProjectStandard) =>
  fields.length > 0 || sections.some((section) => section.required);

/** The ready choice for those who want dates on new issues and nothing else. */
export function DatesSwitch({
  standards,
  manage,
}: {
  /** Undefined until they are loaded. */
  standards: ProjectStandard[] | undefined;
  manage: boolean;
}) {
  const project = useProject();
  const require = useRequireDates(project.id);
  const [asking, setAsking] = useState(false);
  const on = project.standards_enabled;
  // The count is for the wiki pages. Issues that are there already are left alone.
  const pages = useProjectIncomplete(project.id, asking && !on);
  const count = pages.isFetching ? undefined : pages.data?.pages;

  const parts = new Set(
    project.types.filter((type) => type.level === "subtask").map((type) => type.id),
  );
  const asked = standards?.filter((item) => !parts.has(item.type_id)) ?? [];
  const checked = on && asked.length > 0 && asked.every(asksForDates);
  const ownToo =
    !on && standards?.some((item) => item.source === "project" && asksForSomething(item));
  const narrows =
    on &&
    asked.some((item) => item.asks_from === null && asksForSomething(item) && !asksForDates(item));

  return (
    <div className="grid gap-2">
      <SwitchRow
        label={t("standards.dates.label")}
        description={t("standards.dates.hint")}
        checked={checked}
        disabled={!manage || !standards || require.isPending}
        onChange={(next) => {
          if (next && (!on || narrows)) setAsking(true);
          else require.mutate(next);
        }}
      />
      {!asking && <FormError error={require.error} />}
      <ConfirmDialog
        open={asking}
        onOpenChange={setAsking}
        destructive={false}
        title={t("standards.dates.confirmTitle")}
        description={
          <div className="grid gap-2">
            <p>{t(on ? "standards.dates.narrows" : "standards.dates.turnsOn")}</p>
            {ownToo && <p>{t("standards.dates.ownToo")}</p>}
            {count !== undefined && count > 0 && <p>{t("standards.dates.pages", { count })}</p>}
          </div>
        }
        confirmLabel={t("standards.dates.confirm")}
        onConfirm={() => require.mutateAsync(true)}
      />
    </div>
  );
}
