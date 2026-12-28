import { Link } from "@tanstack/react-router";
import { Package } from "lucide-react";
import { useReleaseRepo } from "@/api/git";
import { useUpdateProject } from "@/api/projects";
import { Button } from "@/components/ui/button";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { SwitchRow } from "../components/form";
import { ReleaseByAgent, ReleaseWorkflow } from "../project/release-workflow";
import { useManage } from "../project/use-manage";
import { SettingsPage } from "../settings-page";
import { ProjectReleasesScreenSkeleton } from "../skeletons";

export default function ProjectReleasesRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const { manage, notice } = useManage();
  const update = useUpdateProject(project.id);
  const giver = useReleaseRepo(project.id);
  // It has a sentence between the parts of the page, which would move them when it came later.
  if (giver === undefined) return <ProjectReleasesScreenSkeleton />;
  return (
    <SettingsPage
      title={t("settings.page.releases")}
      howTo="releasesSettings"
      description={notice}
      actions={
        <Button variant="outline" asChild>
          <Link
            to="/w/$slug/p/$projectKey/releases"
            params={{ slug: workspace.slug, projectKey: project.key }}
          >
            <Package aria-hidden="true" className="bar-icon" />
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
      {giver && <p>{t("settings.releases.fromGit", { name: giver.name })}</p>}
      <ReleaseWorkflow />
      <ReleaseByAgent />
    </SettingsPage>
  );
}
