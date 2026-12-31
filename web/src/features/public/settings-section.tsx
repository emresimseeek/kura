import type { ProjectDetail } from "@/api/types";
import { Section } from "@/components/layout";
import { t } from "@/i18n";
import { PublicReleasesSwitch, PublicWikiSwitch } from "./switches";

/** Both switches of a project. For those who manage it, while it is not archived. */
export function ProjectPublicSection({ project }: { project: ProjectDetail }) {
  return (
    <Section title={t("wiki.public.section")}>
      <div className="grid min-w-0 grid-cols-1 gap-6">
        <PublicWikiSwitch
          workspaceId={project.workspace_id}
          projectId={project.id}
          label={t("wiki.public.switch")}
        />
        <PublicReleasesSwitch project={project} />
      </div>
    </Section>
  );
}

/** The wiki that belongs to the workspace and no project. For its owners and admins. */
export function SharedWikiPublicSection({ workspaceId }: { workspaceId: string }) {
  return (
    <Section title={t("wiki.public.section")}>
      <PublicWikiSwitch
        workspaceId={workspaceId}
        projectId={null}
        label={t("wiki.public.sharedSwitch")}
      />
    </Section>
  );
}
