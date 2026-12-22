import { useState } from "react";
import { limits } from "@/api/limits";
import { useUpdateProject } from "@/api/projects";
import type { ProjectDetail } from "@/api/types";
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
      <QuietAgents project={project} locked={locked} />
    </SettingsPage>
  );
}

/** The one text in a project that agents follow, so only people who manage it can write it. */
function AgentText({ project, locked }: { project: ProjectDetail; locked: boolean }) {
  const update = useUpdateProject(project.id);
  const [text, setText] = useState(project.agent_text);
  return (
    <Form
      inline
      onSubmit={() => update.mutateAsync({ agent_text: text })}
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
        onChange={(event) => setText(event.target.value)}
      />
    </Form>
  );
}
