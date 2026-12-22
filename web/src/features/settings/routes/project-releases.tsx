import { Link } from "@tanstack/react-router";
import { useUpdateProject } from "@/api/projects";
import { Button } from "@/components/ui/button";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { SwitchRow } from "../components/form";
import { ReleaseByAgent, ReleaseWorkflow } from "../project/release-workflow";
import { useManage } from "../project/use-manage";
import { SettingsPage } from "../settings-page";

export default function ProjectReleasesRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const { manage, notice } = useManage();
  const update = useUpdateProject(project.id);
  return (
    <SettingsPage
      title={t("settings.page.releases")}
      description={notice}
      actions={
        <Button variant="outline" asChild>
          <Link
            to="/w/$slug/p/$projectKey/releases"
            params={{ slug: workspace.slug, projectKey: project.key }}
          >
            {t("settings.releases.open")}
          </Link>
        </Button>
      }
    >
      <SwitchRow
        label={t("settings.releases.auto")}
        description={t("settings.releases.autoHint")}
        checked={project.release_auto}
        disabled={!manage || update.isPending}
        onChange={(release_auto) => update.mutate({ release_auto })}
      />
      <ReleaseWorkflow />
      <ReleaseByAgent />
    </SettingsPage>
  );
}
