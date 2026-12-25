import { Link } from "@tanstack/react-router";
import { useEffect, useState } from "react";
import { limits } from "@/api/limits";
import { useMembers } from "@/api/members";
import { useSaveIssueType, useUpdateProject } from "@/api/projects";
import type { ProjectDetail } from "@/api/types";
import { Section } from "@/components/layout";
import { TextAreaField, TextField } from "@/components/text-field";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatCompact, formatGroupedInt, formatNumber, parseGroupedInt } from "@/lib/format";
import { ChoiceRow, Form, SwitchRow } from "../components/form";
import { DummyEnvSection } from "../project/dummy-env";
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
      <RunnerProjectSettings key={project.id} project={project} locked={locked} />
    </SettingsPage>
  );
}

/** Runner execution rules grouped into permissions, builds, review, and monthly limits. */
function RunnerProjectSettings({ project, locked }: { project: ProjectDetail; locked: boolean }) {
  const workspace = useWorkspace();
  const update = useUpdateProject(project.id);
  const membersQuery = useMembers(workspace.id);
  const members = membersQuery.data ?? [];

  const [buildMinutes, setBuildMinutes] = useState(String(project.build_minutes ?? 10));
  const [buildSetup, setBuildSetup] = useState(project.build_setup ?? "");
  const [reviewRounds, setReviewRounds] = useState(String(project.agents_review_rounds ?? 3));
  const [ciAttempts, setCiAttempts] = useState(String(project.agents_ci_attempts ?? 3));
  const [monthTokens, setMonthTokens] = useState(() =>
    formatGroupedInt(project.agents_month_tokens ?? 100_000_000),
  );

  useEffect(() => {
    setBuildMinutes(String(project.build_minutes ?? 10));
    setBuildSetup(project.build_setup ?? "");
    setReviewRounds(String(project.agents_review_rounds ?? 3));
    setCiAttempts(String(project.agents_ci_attempts ?? 3));
    setMonthTokens(formatGroupedInt(project.agents_month_tokens ?? 100_000_000));
  }, [
    project.agents_ci_attempts,
    project.agents_month_tokens,
    project.agents_review_rounds,
    project.build_minutes,
    project.build_setup,
  ]);

  const showMerge = project.agents_rights === "full" || project.agents_merge !== "person";
  const showCiAttempts = project.agents_rights !== "local";
  const hasReviewer = Boolean(project.agents_reviewer_id);
  const reviewerOptions = [
    { value: "", label: t("agents.project.reviewerNone") },
    ...members
      .filter((m) => !m.user.program_of && m.user.disabled_at === null)
      .map((m) => ({ value: m.user.id, label: m.user.name })),
  ];

  const internetHint =
    project.agents_internet === "read" ? (
      <>
        {t("agents.project.internet.readHint")}{" "}
        <Link
          to="/settings/mcp-servers"
          className="underline underline-offset-4 hover:text-foreground"
        >
          {t("agents.project.mcpLink")}
        </Link>
      </>
    ) : project.agents_internet === "open" ? (
      <>
        {t("agents.project.internet.openHint")}{" "}
        <Link
          to="/settings/mcp-servers"
          className="underline underline-offset-4 hover:text-foreground"
        >
          {t("agents.project.mcpLink")}
        </Link>
      </>
    ) : undefined;

  return (
    <Section title={t("agents.project.section")}>
      <div className="grid gap-6 pt-2">
        <SwitchRow
          label={t("agents.project.run")}
          description={t("agents.project.runHint")}
          checked={project.agents_run}
          disabled={locked || update.isPending}
          onChange={(agents_run) => update.mutate({ agents_run })}
        />

        {project.agents_run && (
          <>
            <div className="grid gap-4 border-t pt-5">
              <h3 className="font-medium text-muted-foreground text-xs">
                {t("agents.project.group.permissions")}
              </h3>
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
              {showMerge && (
                <div className="grid gap-1">
                  <ChoiceRow
                    label={t("agents.project.merge")}
                    description={
                      project.agents_merge === "auto"
                        ? t("agents.project.merge.autoHint")
                        : project.agents_merge === "top_agent"
                          ? t("agents.project.merge.topAgentHint")
                          : undefined
                    }
                    value={project.agents_merge}
                    disabled={locked || update.isPending}
                    options={[
                      { value: "person", label: t("agents.project.merge.person") },
                      { value: "auto", label: t("agents.project.merge.auto") },
                      { value: "top_agent", label: t("agents.project.merge.top_agent") },
                    ]}
                    onChange={(agents_merge) => update.mutate({ agents_merge })}
                  />
                  {project.agents_merge_note && (
                    <p className="text-[var(--tag-amber)] text-xs">{project.agents_merge_note}</p>
                  )}
                </div>
              )}
              <ChoiceRow
                label={t("agents.project.internet")}
                description={internetHint}
                value={project.agents_internet}
                disabled={locked || update.isPending}
                options={[
                  { value: "off", label: t("agents.project.internet.off") },
                  { value: "read", label: t("agents.project.internet.read") },
                  { value: "open", label: t("agents.project.internet.open") },
                ]}
                onChange={(agents_internet) => update.mutate({ agents_internet })}
              />
              <ChoiceRow
                label={t("agents.project.found")}
                description={
                  project.agents_found === "backlog"
                    ? t("agents.project.found.backlogHint")
                    : t("agents.project.found.todoHint")
                }
                value={project.agents_found}
                disabled={locked || update.isPending}
                options={[
                  { value: "backlog", label: t("agents.project.found.backlog") },
                  { value: "todo", label: t("agents.project.found.todo") },
                ]}
                onChange={(agents_found) => update.mutate({ agents_found })}
              />
            </div>

            <div className="grid gap-4 border-t pt-5">
              <h3 className="font-medium text-muted-foreground text-xs">
                {t("agents.project.group.builds")}
              </h3>
              <div className="grid gap-1">
                <SwitchRow
                  label={t("agents.project.build")}
                  description={t("agents.project.buildHint")}
                  checked={project.agents_build}
                  disabled={locked || update.isPending}
                  onChange={(agents_build) => update.mutate({ agents_build })}
                />
                {project.build_no_worker && (
                  <p className="text-[var(--tag-amber)] text-xs">
                    {t("agents.project.buildNoWorker")}
                  </p>
                )}
              </div>
              {project.agents_build && (
                <>
                  <Form
                    inline
                    submitLabel={t("settings.save")}
                    pending={update.isPending}
                    error={update.error}
                    disabled={locked}
                    onSubmit={() =>
                      update.mutateAsync({
                        build_minutes: Math.max(1, Math.min(60, Number(buildMinutes) || 10)),
                        build_setup: buildSetup,
                      })
                    }
                  >
                    <TextField
                      type="number"
                      min={1}
                      max={60}
                      label={t("agents.project.buildMinutes")}
                      disabled={locked}
                      value={buildMinutes}
                      onChange={(event) => setBuildMinutes(event.target.value)}
                      className="max-w-xs tabular-nums"
                    />
                    <TextAreaField
                      label={t("agents.project.buildSetup")}
                      description={t("agents.project.buildSetupHint")}
                      placeholder="pnpm install --frozen-lockfile"
                      className="min-h-24 font-mono text-[12.5px]"
                      disabled={locked}
                      value={buildSetup}
                      onChange={(event) => setBuildSetup(event.target.value)}
                    />
                  </Form>
                  <div className="border-t pt-4">
                    <DummyEnvSection projectId={project.id} locked={locked} />
                  </div>
                </>
              )}
            </div>

            <div className="grid gap-4 border-t pt-5">
              <h3 className="font-medium text-muted-foreground text-xs">
                {t("agents.project.group.review")}
              </h3>
              <ChoiceRow
                label={t("agents.project.reviewer")}
                value={project.agents_reviewer_id ?? ""}
                disabled={locked || update.isPending}
                options={reviewerOptions}
                onChange={(agents_reviewer_id) => update.mutate({ agents_reviewer_id })}
              />
              {(hasReviewer || showCiAttempts) && (
                <Form
                  inline
                  submitLabel={t("settings.save")}
                  pending={update.isPending}
                  error={update.error}
                  disabled={locked}
                  onSubmit={() =>
                    update.mutateAsync({
                      ...(hasReviewer
                        ? {
                            agents_review_rounds: Math.max(
                              1,
                              Math.min(10, Number(reviewRounds) || 3),
                            ),
                          }
                        : {}),
                      ...(showCiAttempts
                        ? {
                            agents_ci_attempts: Math.max(0, Math.min(20, Number(ciAttempts) || 0)),
                          }
                        : {}),
                    })
                  }
                >
                  <div className="grid grid-cols-2 gap-4 max-sm:grid-cols-1">
                    {hasReviewer && (
                      <TextField
                        type="number"
                        min={1}
                        max={10}
                        label={t("agents.project.reviewRounds")}
                        disabled={locked}
                        value={reviewRounds}
                        onChange={(event) => setReviewRounds(event.target.value)}
                        className="tabular-nums"
                      />
                    )}
                    {showCiAttempts && (
                      <TextField
                        type="number"
                        min={0}
                        max={20}
                        label={t("agents.project.ciAttempts")}
                        disabled={locked}
                        value={ciAttempts}
                        onChange={(event) => setCiAttempts(event.target.value)}
                        className="tabular-nums"
                      />
                    )}
                  </div>
                </Form>
              )}
            </div>

            <div className="grid gap-4 border-t pt-5">
              <h3 className="font-medium text-muted-foreground text-xs">
                {t("agents.project.group.limits")}
              </h3>
              <Form
                inline
                submitLabel={t("settings.save")}
                pending={update.isPending}
                error={update.error}
                disabled={locked}
                onSubmit={() =>
                  update.mutateAsync({
                    agents_month_tokens: parseGroupedInt(monthTokens),
                  })
                }
              >
                <TextField
                  inputMode="numeric"
                  label={t("agents.project.monthTokens")}
                  description={t("agents.project.monthTokensHint", {
                    used: formatCompact(project.agents_month_tokens_used),
                  })}
                  disabled={locked}
                  value={monthTokens}
                  onChange={(event) => setMonthTokens(event.target.value)}
                  onBlur={() => setMonthTokens(formatGroupedInt(monthTokens))}
                  className="max-w-xs tabular-nums"
                />
              </Form>
            </div>
          </>
        )}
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
