import { useState } from "react";
import { limits } from "@/api/limits";
import { useSaveIssueType, useUpdateProject } from "@/api/projects";
import type { ProjectDetail } from "@/api/types";
import { Section } from "@/components/layout";
import { TextAreaField, TextField } from "@/components/text-field";
import { useProject } from "@/features/shell";
import { t } from "@/i18n";
import { formatCompact, formatNumber } from "@/lib/format";
import { ChoiceRow, Form, SwitchRow } from "../components/form";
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
      <RunnerProjectSettings project={project} locked={locked} />
    </SettingsPage>
  );
}

/** Runner execution rules and budgets for the project. */
function RunnerProjectSettings({ project, locked }: { project: ProjectDetail; locked: boolean }) {
  const update = useUpdateProject(project.id);
  const [ciAttempts, setCiAttempts] = useState(String(project.agents_ci_attempts ?? 2));
  const [monthTokens, setMonthTokens] = useState(String(project.agents_month_tokens ?? 100000000));

  return (
    <Section title={t("agents.project.section")}>
      <div className="grid gap-5 pt-2">
        <SwitchRow
          label={t("agents.project.run")}
          description={t("agents.project.runHint")}
          checked={project.agents_run}
          disabled={locked || update.isPending}
          onChange={(agents_run) => update.mutate({ agents_run })}
        />
        <ChoiceRow
          label={t("agents.project.rights")}
          value={project.agents_rights}
          disabled={locked || update.isPending}
          options={[
            { value: "local", label: t("agents.project.rights.local") },
            { value: "pull_request", label: t("agents.project.rights.pull_request") },
            { value: "full", label: t("agents.project.rights.full") },
          ]}
          onChange={(agents_rights) => update.mutate({ agents_rights })}
        />
        <SwitchRow
          label={t("agents.project.build")}
          description={t("agents.project.buildHint")}
          checked={project.agents_build}
          disabled={locked || update.isPending}
          onChange={(agents_build) => update.mutate({ agents_build })}
        />
        <Form
          inline
          submitLabel={t("settings.save")}
          pending={update.isPending}
          error={update.error}
          disabled={locked}
          onSubmit={() =>
            update.mutateAsync({
              agents_ci_attempts: Math.max(0, Number(ciAttempts) || 0),
              agents_month_tokens: Math.max(0, Number(monthTokens) || 0),
            })
          }
        >
          <div className="grid grid-cols-2 gap-4 max-sm:grid-cols-1">
            <TextField
              type="number"
              min={0}
              label={t("agents.project.ciAttempts")}
              disabled={locked}
              value={ciAttempts}
              onChange={(event) => setCiAttempts(event.target.value)}
            />
            <TextField
              type="number"
              min={0}
              label={t("agents.project.monthTokens")}
              description={t("agents.project.monthTokensHint", {
                used: formatCompact(project.agents_month_tokens_used),
              })}
              disabled={locked}
              value={monthTokens}
              onChange={(event) => setMonthTokens(event.target.value)}
            />
          </div>
        </Form>
        {/* Reserved slot: agents_internet (Off, Reading, Open), personal MCP servers, agents_found, reviewer and review rounds. */}
      </div>
    </Section>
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
