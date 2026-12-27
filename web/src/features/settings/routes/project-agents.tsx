import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { accountQuery } from "@/api/account";
import { limits } from "@/api/limits";
import { useMembers } from "@/api/members";
import { useSaveIssueType, useUpdateProject } from "@/api/projects";
import type { ProjectDetail } from "@/api/types";
import { FormError } from "@/components/error-state";
import { Section } from "@/components/layout";
import { TextAreaField, TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectLabel,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatCompact, formatGroupedInt, formatNumber, parseGroupedInt } from "@/lib/format";
import { groupUsers, isRunnerAgent, personName } from "@/lib/person";
import { ChoiceRow, Form, SwitchRow } from "../components/form";
import { DummyEnvSection } from "../project/dummy-env";
import { LeakAllowsSection } from "../project/leak-allows";
import { QuietAgents } from "../project/quiet-agents";
import { useManage } from "../project/use-manage";
import { SettingsPage } from "../settings-page";

export default function ProjectAgentsRoute() {
  const project = useProject();
  const { manage, notice } = useManage();
  const update = useUpdateProject(project.id);
  const locked = !manage || project.archived_at !== null;
  return (
    <SettingsPage title={t("settings.page.forAgents")} howTo="forAgents" description={notice}>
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
  const ownUserId = useQuery({ ...accountQuery, enabled: false }).data?.id;
  const workspace = useWorkspace();
  const update = useUpdateProject(project.id);
  const membersQuery = useMembers(workspace.id);
  const members = membersQuery.data ?? [];

  const showMerge = project.agents_rights === "full" || project.agents_merge !== "person";
  const showCiAttempts = project.agents_rights !== "local";
  const hasReviewer = Boolean(project.agents_reviewer_id);
  const reviewerUsers = members
    .map((m) => m.user)
    .filter(
      (u) =>
        u.id === project.agents_reviewer_id ||
        (!u.program_of && u.disabled_at === null && (u.kind === "human" || isRunnerAgent(u))),
    );
  const groupedReviewers = groupUsers(reviewerUsers, ownUserId);
  const reviewerGroups = [
    { key: "people", heading: t("common.group.people"), items: groupedReviewers.people },
    { key: "agents", heading: t("common.group.agents"), items: groupedReviewers.agents },
    { key: "programs", heading: t("common.group.programs"), items: groupedReviewers.programs },
  ].filter((group) => group.items.length > 0);

  const internetHint = (
    <>
      {project.agents_internet === "off"
        ? t("agents.project.internet.offHint")
        : project.agents_internet === "docs"
          ? t("agents.project.internet.docsHint")
          : project.agents_internet === "read"
            ? t("agents.project.internet.readHint")
            : t("agents.project.internet.openHint")}{" "}
      {project.agents_internet !== "open" && <>{t("agents.project.internet.opencodeNote")} </>}
      {project.agents_internet !== "off" && (
        <Link
          to="/settings/mcp-servers"
          className="underline underline-offset-4 hover:text-foreground"
        >
          {t("agents.project.mcpLink")}
        </Link>
      )}
    </>
  );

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
                  {project.agents_merge !== "person" && project.agents_rights !== "full" && (
                    <p className="text-[var(--tag-amber)] text-xs">
                      {t("agents.project.merge.note")}
                    </p>
                  )}
                </div>
              )}
              <div className="grid gap-3">
                <ChoiceRow
                  label={t("agents.project.release")}
                  description={
                    project.agents_release === "top_agent"
                      ? t("agents.project.release.topAgentHint")
                      : t("agents.project.release.personHint")
                  }
                  value={project.agents_release}
                  disabled={locked || update.isPending}
                  options={[
                    { value: "person", label: t("agents.project.release.person") },
                    { value: "top_agent", label: t("agents.project.release.top_agent") },
                  ]}
                  onChange={(agents_release) => update.mutate({ agents_release })}
                />
                {project.agents_release === "top_agent" && (
                  <ReleaseMinutesForm project={project} locked={locked} />
                )}
              </div>
              {project.agents_rights !== "local" && (
                <ChoiceRow
                  label={t("agents.project.follow")}
                  description={
                    project.agents_follow === "always"
                      ? t("agents.project.follow.alwaysHint")
                      : project.agents_follow === "needed"
                        ? t("agents.project.follow.neededHint")
                        : undefined
                  }
                  value={project.agents_follow}
                  disabled={locked || update.isPending}
                  options={[
                    { value: "never", label: t("agents.project.follow.never") },
                    { value: "needed", label: t("agents.project.follow.needed") },
                    { value: "always", label: t("agents.project.follow.always") },
                  ]}
                  onChange={(agents_follow) => update.mutate({ agents_follow })}
                />
              )}
              {project.agents_rights !== "local" && (
                <SwitchRow
                  label={t("agents.project.stack")}
                  description={t("agents.project.stackHint")}
                  checked={project.agents_stack}
                  disabled={locked || update.isPending}
                  onChange={(agents_stack) => update.mutate({ agents_stack })}
                />
              )}
              <ChoiceRow
                label={t("agents.project.internet")}
                description={internetHint}
                value={project.agents_internet}
                disabled={locked || update.isPending}
                options={[
                  { value: "off", label: t("agents.project.internet.off") },
                  { value: "docs", label: t("agents.project.internet.docs") },
                  { value: "read", label: t("agents.project.internet.read") },
                  { value: "open", label: t("agents.project.internet.open") },
                ]}
                onChange={(agents_internet) => update.mutate({ agents_internet })}
              />
              <BuildNetworkForm project={project} locked={locked} />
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
              <ChoiceRow
                label={t("agents.project.answer")}
                value={project.agents_answer}
                disabled={locked || update.isPending}
                options={[
                  { value: "people", label: t("agents.project.answer.people") },
                  { value: "above", label: t("agents.project.answer.above") },
                ]}
                onChange={(agents_answer) => update.mutate({ agents_answer })}
              />
              <ChoiceRow
                label={t("agents.project.plans")}
                value={project.agents_plans}
                disabled={locked || update.isPending}
                options={[
                  { value: "people", label: t("agents.project.plans.people") },
                  { value: "above", label: t("agents.project.plans.above") },
                ]}
                onChange={(agents_plans) => update.mutate({ agents_plans })}
              />
              <SwitchRow
                label={t("agents.project.side")}
                description={t("agents.project.sideHint")}
                checked={project.agents_side}
                disabled={locked || update.isPending}
                onChange={(agents_side) => update.mutate({ agents_side })}
              />
              <SwitchRow
                label={t("agents.project.leadWatch")}
                description={t("agents.project.leadWatchHint")}
                checked={project.agents_lead_watch}
                disabled={locked || update.isPending}
                onChange={(agents_lead_watch) => update.mutate({ agents_lead_watch })}
              />
              <NewIssuesForm project={project} locked={locked} />
              <SwitchRow
                label={t("agents.project.coauthor")}
                description={t("agents.project.coauthorHint")}
                checked={project.agents_coauthor}
                disabled={locked || update.isPending}
                onChange={(agents_coauthor) => update.mutate({ agents_coauthor })}
              />
              <div className="border-t pt-4">
                <LeakAllowsSection projectId={project.id} locked={locked} />
              </div>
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
                  <SwitchRow
                    label={t("agents.project.browser")}
                    description={t("agents.project.browserHint")}
                    checked={project.agents_browser}
                    disabled={locked || update.isPending}
                    onChange={(agents_browser) => update.mutate({ agents_browser })}
                  />
                  <BuildSettingsForm project={project} locked={locked} />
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
              <div className="flex min-h-9 flex-wrap items-center justify-between gap-x-6 gap-y-2 @max-xl:flex-col @max-xl:items-stretch">
                <label htmlFor="project-reviewer" className="text-sm font-medium">
                  {t("agents.project.reviewer")}
                </label>
                <Select
                  value={project.agents_reviewer_id ?? "__empty__"}
                  disabled={locked || update.isPending}
                  onValueChange={(next) =>
                    update.mutate({ agents_reviewer_id: next === "__empty__" ? "" : next })
                  }
                >
                  <SelectTrigger id="project-reviewer" className="w-60 max-w-full @max-xl:w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent position="popper" align="start">
                    <SelectItem value="__empty__">
                      <span className="truncate">{t("agents.project.reviewerNone")}</span>
                    </SelectItem>
                    {reviewerGroups.map((group) => (
                      <SelectGroup key={group.key}>
                        <SelectLabel>{group.heading}</SelectLabel>
                        {group.items.map((u) => (
                          <SelectItem key={u.id} value={u.id}>
                            <span className="truncate">{personName(u)}</span>
                          </SelectItem>
                        ))}
                      </SelectGroup>
                    ))}
                  </SelectContent>
                </Select>
              </div>
              {(hasReviewer || showCiAttempts) && (
                <ReviewSettingsForm
                  project={project}
                  locked={locked}
                  hasReviewer={hasReviewer}
                  showCiAttempts={showCiAttempts}
                />
              )}
            </div>

            <div className="grid gap-4 border-t pt-5">
              <h3 className="font-medium text-muted-foreground text-xs">
                {t("agents.project.group.limits")}
              </h3>
              <MonthTokensForm project={project} locked={locked} />
            </div>
          </>
        )}
      </div>
    </Section>
  );
}

function BuildNetworkForm({ project, locked }: { project: ProjectDetail; locked: boolean }) {
  const update = useUpdateProject(project.id);
  const savedHosts = project.build_net_hosts ?? [];
  const savedText = savedHosts.join("\n");
  const [typed, setTyped] = useState<string | null>(null);
  const text = typed ?? savedText;
  const parsed = text
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean);
  const dirty = typed !== null && parsed.join("\n") !== savedText;

  const saveHosts = async () => {
    await update.mutateAsync({ build_net_hosts: parsed });
    setTyped((curr) => (curr === typed ? null : curr));
  };

  return (
    <div className="grid gap-3 border-t pt-4">
      <SwitchRow
        label={t("agents.project.buildNetList")}
        description={t("agents.project.buildNetListHint")}
        checked={project.build_net_list}
        disabled={locked || update.isPending}
        onChange={(build_net_list) => update.mutate({ build_net_list })}
      />
      {project.build_net_list && (
        <Form
          inline
          submitLabel={t("settings.save")}
          pending={update.isPending}
          error={update.error}
          disabled={locked || !dirty}
          onSubmit={saveHosts}
        >
          <TextAreaField
            label={t("agents.project.buildNetHosts")}
            description={t("agents.project.buildNetHostsHint")}
            placeholder="packages.example.com"
            className="min-h-24 font-mono text-[12.5px]"
            disabled={locked}
            value={text}
            onChange={(event) => setTyped(event.target.value)}
          />
        </Form>
      )}
    </div>
  );
}

function ReleaseMinutesForm({ project, locked }: { project: ProjectDetail; locked: boolean }) {
  const update = useUpdateProject(project.id);
  const [typed, setTyped] = useState<string | null>(null);
  const saved = project.agents_release_minutes ?? 30;
  const value = typed ?? String(saved);
  const dirty = typed !== null && Number(value) !== saved;
  const save = async (event: React.FormEvent) => {
    event.preventDefault();
    if (locked || !dirty) return;
    const next = Math.max(0, Math.min(1440, Math.round(Number(value) || 0)));
    await update.mutateAsync({ agents_release_minutes: next });
    setTyped((curr) => (curr === typed ? null : curr));
  };
  return (
    <form onSubmit={(e) => void save(e)} className="grid gap-1">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <label htmlFor="project-agents-release-minutes" className="font-medium">
            {t("agents.project.releaseMinutes")}
          </label>
          <p className="text-muted-foreground">{t("agents.project.releaseMinutesHint")}</p>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          {dirty && !locked && (
            <Button type="submit" size="sm" pending={update.isPending}>
              {t("settings.save")}
            </Button>
          )}
          <Input
            id="project-agents-release-minutes"
            type="number"
            min={0}
            max={1440}
            disabled={locked}
            value={value}
            onChange={(event) => setTyped(event.target.value)}
            className="w-40 shrink-0 tabular-nums"
          />
        </div>
      </div>
      {update.error && <FormError error={update.error} />}
    </form>
  );
}

function NewIssuesForm({ project, locked }: { project: ProjectDetail; locked: boolean }) {
  const update = useUpdateProject(project.id);
  const [typed, setTyped] = useState<string | null>(null);
  const value = typed ?? String(project.agents_new_issues ?? 10);
  const dirty = typed !== null && Number(value) !== (project.agents_new_issues ?? 10);
  const save = async (event: React.FormEvent) => {
    event.preventDefault();
    if (locked || !dirty) return;
    const next = Math.max(0, Math.min(50, Number(value) || 0));
    await update.mutateAsync({ agents_new_issues: next });
    setTyped((curr) => (curr === typed ? null : curr));
  };
  return (
    <form onSubmit={(e) => void save(e)} className="grid gap-1">
      <div className="flex items-start justify-between gap-4">
        <div className="min-w-0">
          <label htmlFor="project-agents-new-issues" className="font-medium">
            {t("agents.project.newIssues")}
          </label>
          <p className="text-muted-foreground">{t("agents.project.newIssuesHint")}</p>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          {dirty && !locked && (
            <Button type="submit" size="sm" pending={update.isPending}>
              {t("settings.save")}
            </Button>
          )}
          <Input
            id="project-agents-new-issues"
            type="number"
            min={0}
            max={50}
            disabled={locked}
            value={value}
            onChange={(event) => setTyped(event.target.value)}
            className="w-40 shrink-0 tabular-nums"
          />
        </div>
      </div>
      {update.error && <FormError error={update.error} />}
    </form>
  );
}

function BuildSettingsForm({ project, locked }: { project: ProjectDetail; locked: boolean }) {
  const update = useUpdateProject(project.id);
  const [minutesTyped, setMinutesTyped] = useState<string | null>(null);
  const [setupTyped, setSetupTyped] = useState<string | null>(null);
  const minutes = minutesTyped ?? String(project.build_minutes ?? 10);
  const setup = setupTyped ?? project.build_setup ?? "";
  const minutesDirty = minutesTyped !== null && Number(minutes) !== (project.build_minutes ?? 10);
  const saveMinutes = async () => {
    await update.mutateAsync({ build_minutes: Math.max(1, Math.min(60, Number(minutes) || 10)) });
    setMinutesTyped((curr) => (curr === minutesTyped ? null : curr));
  };
  const saveSetup = async () => {
    await update.mutateAsync({ build_setup: setup });
    setSetupTyped((curr) => (curr === setupTyped ? null : curr));
  };
  return (
    <div className="grid gap-4">
      <div className="flex items-center justify-between gap-4">
        <div className="min-w-0">
          <label htmlFor="project-build-minutes" className="font-medium">
            {t("agents.project.buildMinutes")}
          </label>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          {minutesDirty && !locked && (
            <Button
              type="button"
              size="sm"
              pending={update.isPending}
              onClick={() => void saveMinutes()}
            >
              {t("settings.save")}
            </Button>
          )}
          <Input
            id="project-build-minutes"
            type="number"
            min={1}
            max={60}
            disabled={locked}
            value={minutes}
            onChange={(event) => setMinutesTyped(event.target.value)}
            className="w-40 shrink-0 tabular-nums"
          />
        </div>
      </div>
      <Form
        inline
        submitLabel={t("settings.save")}
        pending={update.isPending}
        error={update.error}
        disabled={locked}
        onSubmit={saveSetup}
      >
        <TextAreaField
          label={t("agents.project.buildSetup")}
          description={t("agents.project.buildSetupHint")}
          placeholder="pnpm install --frozen-lockfile"
          className="min-h-24 font-mono text-[12.5px]"
          disabled={locked}
          value={setup}
          onChange={(event) => setSetupTyped(event.target.value)}
        />
      </Form>
    </div>
  );
}

function ReviewSettingsForm({
  project,
  locked,
  hasReviewer,
  showCiAttempts,
}: {
  project: ProjectDetail;
  locked: boolean;
  hasReviewer: boolean;
  showCiAttempts: boolean;
}) {
  const update = useUpdateProject(project.id);
  const [roundsTyped, setRoundsTyped] = useState<string | null>(null);
  const [ciTyped, setCiTyped] = useState<string | null>(null);
  const rounds = roundsTyped ?? String(project.agents_review_rounds ?? 3);
  const ci = ciTyped ?? String(project.agents_ci_attempts ?? 3);
  const save = async () => {
    await update.mutateAsync({
      ...(hasReviewer
        ? { agents_review_rounds: Math.max(1, Math.min(10, Number(rounds) || 3)) }
        : {}),
      ...(showCiAttempts ? { agents_ci_attempts: Math.max(0, Math.min(20, Number(ci) || 0)) } : {}),
    });
    setRoundsTyped((curr) => (curr === roundsTyped ? null : curr));
    setCiTyped((curr) => (curr === ciTyped ? null : curr));
  };
  return (
    <Form
      inline
      submitLabel={t("settings.save")}
      pending={update.isPending}
      error={update.error}
      disabled={locked}
      onSubmit={save}
    >
      <div className="grid grid-cols-2 gap-4 max-sm:grid-cols-1">
        {hasReviewer && (
          <TextField
            type="number"
            min={1}
            max={10}
            label={t("agents.project.reviewRounds")}
            disabled={locked}
            value={rounds}
            onChange={(event) => setRoundsTyped(event.target.value)}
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
            value={ci}
            onChange={(event) => setCiTyped(event.target.value)}
            className="tabular-nums"
          />
        )}
      </div>
    </Form>
  );
}

function MonthTokensForm({ project, locked }: { project: ProjectDetail; locked: boolean }) {
  const update = useUpdateProject(project.id);
  const [typed, setTyped] = useState<string | null>(null);
  const [atOnceTyped, setAtOnceTyped] = useState<string | null>(null);
  const value = typed ?? formatGroupedInt(project.agents_month_tokens ?? 100_000_000);
  const atOnce = atOnceTyped ?? String(project.agents_at_once ?? 5);
  const save = async () => {
    await update.mutateAsync({
      agents_month_tokens: parseGroupedInt(value),
      agents_at_once: Math.max(1, Math.min(50, Number(atOnce) || 5)),
    });
    setTyped((curr) => (curr === typed ? null : curr));
    setAtOnceTyped((curr) => (curr === atOnceTyped ? null : curr));
  };
  return (
    <Form
      inline
      submitLabel={t("settings.save")}
      pending={update.isPending}
      error={update.error}
      disabled={locked}
      onSubmit={save}
    >
      <div
        id="project-agents-at-once"
        className="grid grid-cols-2 gap-4 scroll-mt-6 max-sm:grid-cols-1"
      >
        <TextField
          type="number"
          min={1}
          max={50}
          label={t("agents.project.atOnce")}
          description={t("agents.project.atOnceHint")}
          disabled={locked}
          value={atOnce}
          onChange={(event) => setAtOnceTyped(event.target.value)}
          className="tabular-nums"
        />
        <TextField
          inputMode="numeric"
          label={t("agents.project.monthTokens")}
          description={t("agents.project.monthTokensHint", {
            used: formatCompact(project.agents_month_tokens_used),
          })}
          disabled={locked}
          value={value}
          onChange={(event) => setTyped(event.target.value)}
          onBlur={() => setTyped((curr) => (curr === null ? null : formatGroupedInt(curr)))}
          className="tabular-nums"
        />
      </div>
    </Form>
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
