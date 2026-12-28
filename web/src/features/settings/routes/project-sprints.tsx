import { useUpdateProject } from "@/api/projects";
import { useProject } from "@/features/shell";
import { t } from "@/i18n";
import { SwitchRow } from "../components/form";
import { useManage } from "../project/use-manage";
import { SettingsPage } from "../settings-page";

export default function ProjectSprintsRoute() {
  const project = useProject();
  const { manage, notice } = useManage();
  const update = useUpdateProject(project.id);
  return (
    <SettingsPage title={t("settings.page.sprints")} description={notice}>
      <SwitchRow
        label={t("settings.sprints.enable")}
        description={t("settings.sprints.hint")}
        checked={project.sprints_enabled}
        disabled={!manage || update.isPending}
        onChange={(sprints_enabled) => update.mutate({ sprints_enabled })}
      />
      {project.sprints_enabled && (
        <SwitchRow
          label={t("settings.sprints.auto")}
          description={t("settings.sprints.autoHint")}
          checked={project.sprints_auto}
          disabled={!manage || update.isPending}
          onChange={(sprints_auto) => update.mutate({ sprints_auto })}
        />
      )}
    </SettingsPage>
  );
}
