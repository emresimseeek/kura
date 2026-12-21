import { canManageProject } from "@/api/projects";
import { useProject } from "@/features/shell";
import { t } from "@/i18n";

/** Project settings are changed by people who manage the project. */
export function useManage() {
  const manage = canManageProject(useProject());
  return { manage, notice: manage ? undefined : t("settings.readOnly") };
}
