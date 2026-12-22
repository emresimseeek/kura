import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { apiUrl } from "@/api/client";
import type { Project } from "@/api/types";
import { Section } from "@/components/layout";
import { releaseWorkflow } from "@/features/planning/release-data";
import { t } from "@/i18n";

export const workflowFile = ".github/workflows/kura-release.yml";

/** The workflow for GitHub Actions, with the address of this server and the project. */
export function workflowOf(project: Pick<Project, "id" | "key">) {
  const address = new URL(apiUrl(`/projects/${project.id}/releases/publish`), window.location.href);
  return releaseWorkflow(address.href, project.key);
}

/** What has to be done around the workflow. Also stands while the project loads. */
export function WorkflowSteps({
  projectKey,
  children,
}: {
  projectKey: string;
  /** The workflow itself. */
  children: ReactNode;
}) {
  return (
    <Section
      title={t("settings.releases.ci")}
      description={t("settings.releases.ciHint", { project: projectKey })}
    >
      <ol className="grid list-decimal grid-cols-1 gap-2 pl-5 marker:text-muted-foreground">
        <li>
          {t("settings.releases.ciKey")}{" "}
          <Link to="/settings/api-keys" className="underline underline-offset-3">
            {t("settings.releases.ciKeyLink")}
          </Link>
        </li>
        <li>{t("settings.releases.ciSecret", { secret: "KURA_KEY" })}</li>
        <li>{t("settings.releases.ciFile")}</li>
      </ol>
      {children}
    </Section>
  );
}
