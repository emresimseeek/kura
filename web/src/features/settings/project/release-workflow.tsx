import { Link } from "@tanstack/react-router";
import { useReleases } from "@/api/planning";
import { Section } from "@/components/layout";
import { nextName, nextRelease } from "@/features/planning/release-data";
import { useProject, useWorkspace } from "@/features/shell";
import { useToday } from "@/hooks/use-today";
import { t } from "@/i18n";
import { CopyBlock, CopyField } from "../components/form";
import { WorkflowSteps, workflowFile, workflowOf } from "./release-steps";

/** The workflow for GitHub Actions, ready to copy, and what has to be done around it. */
export function ReleaseWorkflow() {
  const project = useProject();
  return (
    <WorkflowSteps projectKey={project.key}>
      <CopyBlock keepLines label={workflowFile} value={workflowOf(project)} />
    </WorkflowSteps>
  );
}

/** A sentence that gives the work to an agent. */
export function ReleaseByAgent() {
  const workspace = useWorkspace();
  const project = useProject();
  const releases = useReleases(project.id).data ?? [];
  const year = Number(useToday().slice(0, 4));
  const names = releases.map((release) => release.name);
  const name = nextRelease(releases)?.name ?? (nextName(names, year) || "v1.0.0");
  return (
    <Section title={t("settings.releases.agent")}>
      <CopyField
        label={t("settings.releases.agentLabel")}
        value={t("settings.releases.agentText", { name, project: project.key })}
      />
      <p>
        <Link
          to="/settings/w/$slug/agents"
          params={{ slug: workspace.slug }}
          className="underline underline-offset-3"
        >
          {t("settings.releases.agentLink")}
        </Link>
      </p>
    </Section>
  );
}
