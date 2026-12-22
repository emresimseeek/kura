import { useState } from "react";
import { limits } from "@/api/limits";
import { useSaveIssueType, useUpdateProject } from "@/api/projects";
import type { ProjectDetail } from "@/api/types";
import { Section } from "@/components/layout";
import { TextAreaField } from "@/components/text-field";
import { useProject } from "@/features/shell";
import { t } from "@/i18n";
import { formatNumber } from "@/lib/format";
import { Form, SwitchRow } from "../components/form";
import { QuietAgents } from "../project/quiet-agents";
import { useManage } from "../project/use-manage";
import { SettingsPage } from "../settings-page";

export default function ProjectAgentsRoute() {
  const project = useProject();
  const { manage, notice } = useManage();
  const update = useUpdateProject(project.id);
  const locked = !manage || project.archived_at !== null;
  return (
    <SettingsPage title={t("settings.page.forAgents")} description={notice}>
      <AgentText key={project.id} project={project} locked={locked} />
      <SwitchRow
        label={t("settings.project.approval")}
        description={t("settings.project.approvalHint")}
        checked={project.agent_approval}
        disabled={locked || update.isPending}
        onChange={(agent_approval) => update.mutate({ agent_approval })}
      />
      <PlanFirst project={project} locked={locked} />
      <QuietAgents project={project} locked={locked} />
    </SettingsPage>
  );
}

/** For which types an agent needs an approved plan before it can finish an issue. */
function PlanFirst({ project, locked }: { project: ProjectDetail; locked: boolean }) {
  const save = useSaveIssueType(project.id);
  return (
    <Section title={t("settings.planFirst.title")} description={t("settings.planFirst.hint")}>
      <div className="grid gap-4 pt-2">
        {project.types
          .filter((type) => type.level !== "subtask")
          .map((type) => (
            <SwitchRow
              key={type.id}
              label={type.name}
              checked={type.plan_first_at !== null}
              disabled={locked || save.isPending}
              onChange={(plan_first) => save.mutate({ id: type.id, plan_first })}
            />
          ))}
      </div>
    </Section>
  );
}

/** The one text in a project that agents follow, so only people who manage it can write it. */
function AgentText({ project, locked }: { project: ProjectDetail; locked: boolean }) {
  const update = useUpdateProject(project.id);
  // Until somebody types, the text follows what others save. An old one would replace theirs.
  const [typed, setTyped] = useState<string | null>(null);
  const text = typed ?? project.agent_text;
  const save = async () => {
    await update.mutateAsync({ agent_text: text });
    // What was typed since then stays.
    setTyped((now) => (now === typed ? null : now));
  };
  return (
    <Form
      inline
      onSubmit={save}
      submitLabel={t("settings.agentText.save")}
      pending={update.isPending}
      disabled={locked || text.trim() === project.agent_text}
    >
      <TextAreaField
        label={t("settings.agentText.label")}
        description={
          <>
            {t("settings.agentText.hint")}{" "}
            <span className="whitespace-nowrap tabular-nums">
              {t("settings.agentText.length", {
                used: formatNumber(text.length),
                limit: formatNumber(limits.agentText),
              })}
            </span>
          </>
        }
        placeholder={t("settings.agentText.example")}
        className="min-h-60"
        maxLength={limits.agentText}
        disabled={locked}
        value={text}
        onChange={(event) => setTyped(event.target.value)}
      />
    </Form>
  );
}
