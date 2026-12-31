import { Link } from "@tanstack/react-router";
import { type ReactNode, useEffect, useId, useRef, useState } from "react";
import { usePauseAgent, useResumeAgent } from "@/api/agents";
import { ApiError } from "@/api/client";
import { useAgentSetup, useRunners, useSaveAgentSetup, useUpdateTeamNode } from "@/api/runners";
import type { AgentSetupInput, Member, RunnerProgramName, SetupWakes, TeamNode } from "@/api/types";
import { ProgramLogo } from "@/components/agent-programs";
import { Choice } from "@/components/choice";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { FormError } from "@/components/error-state";
import { ScrollArea } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { formatCompact, formatGroupedInt, parseGroupedInt } from "@/lib/format";
import { type AgentFieldPermissions, canReparent } from "./logic";
import {
  effortLabel,
  getModelEfforts,
  getModelListEmptyReason,
  getRunnerModels,
  ModelPicker,
  resolveInitialEnabled,
  shouldPreselectRunner,
} from "./model-picker";

const controlHeight = "h-[34px] data-[size=default]:h-[34px]";

const runnerPrograms: readonly { value: RunnerProgramName; label: string }[] = [
  { value: "claude code", label: "Claude Code" },
  { value: "codex", label: "Codex" },
  { value: "antigravity", label: "Antigravity" },
  { value: "opencode", label: "OpenCode" },
];

interface AgentSettingsViewProps {
  projectId: string;
  node: TeamNode;
  nodes: readonly TeamNode[];
  members: readonly Member[];
  perms: AgentFieldPermissions;
  onRemove: () => void;
}

/** Agent settings matching D-settings-dark.png / D-settings-light.png with owner read-only rules. */
export function AgentSettingsView({
  projectId,
  node,
  nodes,
  members,
  perms,
  onRemove,
}: AgentSettingsViewProps) {
  const setupQuery = useAgentSetup(node.agent_id, perms.canReadSetup);
  const runnersQuery = useRunners(perms.canReadSetup);
  const saveSetup = useSaveAgentSetup(node.agent_id);
  const updateNode = useUpdateTeamNode(projectId);
  const pauseAgent = usePauseAgent();
  const resumeAgent = useResumeAgent();
  const idPrefix = useId();

  const agentMember = members.find((m) => m.user.id === node.agent_id)?.user;
  const ownerName =
    members.find((m) => m.user.id === node.owner_id)?.user.name ?? t("common.unknownUser");
  const isPaused = Boolean(agentMember?.paused_at);

  const [role, setRole] = useState(node.role);
  const [purpose, setPurpose] = useState(node.purpose);
  const [duty, setDuty] = useState<"auto" | "divides" | "works">(node.duty);
  const [parentId, setParentId] = useState(node.parent_id ?? "__root__");
  const [program, setProgram] = useState<RunnerProgramName>(
    (node.effective_program as RunnerProgramName) || "claude code",
  );
  const [runnerId, setRunnerId] = useState("");
  const [model, setModel] = useState(node.effective_model);
  const [effort, setEffort] = useState(node.effective_effort || "high");
  const [fallbackProgram, setFallbackProgram] = useState<RunnerProgramName | "">("");
  const [fallbackModel, setFallbackModel] = useState("");
  const [fallbackEffort, setFallbackEffort] = useState("high");
  const [fallbackSignedOut, setFallbackSignedOut] = useState(false);
  const [repairModel, setRepairModel] = useState("");
  const [repairEffort, setRepairEffort] = useState("");
  const [instructions, setInstructions] = useState(node.effective_instructions);
  const [wakes, setWakes] = useState<SetupWakes>({
    assigned: true,
    answered: true,
    comment: false,
    mentioned: true,
    ci: true,
  });
  const [worksFor, setWorksFor] = useState<"owner" | "managers" | "members">("owner");
  const [worksForAgents, setWorksForAgents] = useState<string[]>([]);
  const [ownPrograms, setOwnPrograms] = useState(true);
  const [atOnce, setAtOnce] = useState("1");
  const [maxMinutes, setMaxMinutes] = useState("120");
  const [maxDayTokens, setMaxDayTokens] = useState(() => formatGroupedInt(15_000_000));
  const [maxJobTokens, setMaxJobTokens] = useState(() => formatGroupedInt(3_000_000));
  // Until somebody types one it is the name of the agent, without its owner.
  const [typedGitName, setGitName] = useState<string | null>(null);
  const gitName = typedGitName ?? agentMember?.name ?? "";
  const [gitEmail, setGitEmail] = useState("");
  const [brainAfterWeb, setBrainAfterWeb] = useState(false);
  const [enabled, setEnabled] = useState(() =>
    resolveInitialEnabled(node.has_setup, node.setup_enabled, setupQuery.data),
  );
  const [confirmMoveOpen, setConfirmMoveOpen] = useState(false);
  const lastAgentIdRef = useRef(node.agent_id);
  const preselectedAgentRef = useRef<string | null>(null);

  useEffect(() => {
    if (lastAgentIdRef.current !== node.agent_id) {
      lastAgentIdRef.current = node.agent_id;
      preselectedAgentRef.current = null;
      setRunnerId("");
      setFallbackProgram("");
      setFallbackModel("");
      setFallbackEffort("high");
      setFallbackSignedOut(false);
      setRepairModel("");
      setRepairEffort("");
    }
    setRole(node.role);
    setPurpose(node.purpose);
    setDuty(node.duty);
    setParentId(node.parent_id ?? "__root__");
    setProgram((node.effective_program as RunnerProgramName) || "claude code");
    setModel(node.effective_model);
    setEffort(node.effective_effort || "high");
    setInstructions(node.effective_instructions);
    setEnabled(resolveInitialEnabled(node.has_setup, node.setup_enabled, setupQuery.data));
  }, [node, setupQuery.data]);

  useEffect(() => {
    if (setupQuery.data === undefined) return;
    if (setupQuery.data === null) {
      setEnabled(true);
      return;
    }
    const setup = setupQuery.data;
    setProgram(setup.program);
    setRunnerId(setup.runner_id ?? "");
    setModel(setup.model);
    setEffort(setup.effort || "high");
    setFallbackProgram(setup.fallback_program || "");
    setFallbackModel(setup.fallback_model || "");
    setFallbackEffort(setup.fallback_effort || "high");
    setFallbackSignedOut(Boolean(setup.fallback_signed_out));
    setRepairModel(setup.repair_model || "");
    setRepairEffort(setup.repair_effort || "");
    setInstructions(setup.instructions);
    setWakes(setup.wakes);
    setWorksFor(setup.works_for);
    setWorksForAgents(setup.works_for_agents ?? []);
    setOwnPrograms(setup.own_programs ?? false);
    setAtOnce(String(setup.at_once));
    setMaxMinutes(String(setup.max_minutes));
    setMaxDayTokens(formatGroupedInt(setup.max_day_tokens));
    setMaxJobTokens(formatGroupedInt(setup.max_job_tokens));
    setGitName(setup.git_name);
    setGitEmail(setup.git_email);
    setBrainAfterWeb(setup.brain_after_web);
    setEnabled(setup.enabled);
  }, [setupQuery.data]);

  const runners = runnersQuery.data ?? [];
  const selectedRunner = runners.find((r) => r.id === runnerId);
  const programModels = getRunnerModels(selectedRunner, program);
  const modelListEmptyReason = getModelListEmptyReason(selectedRunner, program);
  const modelEfforts = getModelEfforts(programModels, model);
  const effortOptions = modelEfforts.includes(effort) ? modelEfforts : [effort, ...modelEfforts];
  const repairEfforts = getModelEfforts(programModels, repairModel || model);
  const repairEffortOptions =
    repairEffort && !repairEfforts.includes(repairEffort)
      ? [repairEffort, ...repairEfforts]
      : repairEfforts;
  const fallbackModels = fallbackProgram ? getRunnerModels(selectedRunner, fallbackProgram) : [];
  const fallbackListEmptyReason = fallbackProgram
    ? getModelListEmptyReason(selectedRunner, fallbackProgram)
    : null;
  const fallbackEfforts = getModelEfforts(fallbackModels, fallbackModel);
  const fallbackEffortOptions = fallbackEfforts.includes(fallbackEffort)
    ? fallbackEfforts
    : [fallbackEffort, ...fallbackEfforts];
  const sameFallback =
    fallbackProgram !== "" && fallbackProgram === program && fallbackModel.trim() === model.trim();

  useEffect(() => {
    if (!perms.canEditSetup || preselectedAgentRef.current === node.agent_id) return;
    const picked = shouldPreselectRunner(setupQuery.isSuccess, setupQuery.data, runners);
    if (!picked) return;
    preselectedAgentRef.current = node.agent_id;
    setRunnerId((current) => current || picked);
  }, [perms.canEditSetup, node.agent_id, setupQuery.isSuccess, setupQuery.data, runners]);

  const handleProgramChange = (nextProgram: RunnerProgramName) => {
    if (nextProgram === program) return;
    setProgram(nextProgram);
    setModel("");
    const nextModels = getRunnerModels(selectedRunner, nextProgram);
    const nextEfforts = getModelEfforts(nextModels, "");
    if (!nextEfforts.includes(effort)) {
      setEffort(nextEfforts.includes("high") ? "high" : (nextEfforts[0] ?? "high"));
    }
    setRepairModel("");
    if (repairEffort && !nextEfforts.includes(repairEffort)) {
      setRepairEffort("");
    }
  };

  const handleModelChange = (nextModel: string) => {
    setModel(nextModel);
    const nextEfforts = getModelEfforts(programModels, nextModel);
    if (!nextEfforts.includes(effort)) {
      setEffort(nextEfforts.includes("high") ? "high" : (nextEfforts[0] ?? "high"));
    }
  };

  const handleRepairModelChange = (nextModel: string) => {
    setRepairModel(nextModel);
    const nextEfforts = getModelEfforts(programModels, nextModel || model);
    if (repairEffort && !nextEfforts.includes(repairEffort)) {
      setRepairEffort("");
    }
  };

  const handleFallbackProgramChange = (nextValue: string) => {
    if (nextValue === "__none__") {
      setFallbackProgram("");
      setFallbackModel("");
      setFallbackEffort("high");
      setFallbackSignedOut(false);
      return;
    }
    const nextProgram = nextValue as RunnerProgramName;
    if (nextProgram === fallbackProgram) return;
    setFallbackProgram(nextProgram);
    setFallbackModel("");
    const nextModels = getRunnerModels(selectedRunner, nextProgram);
    const nextEfforts = getModelEfforts(nextModels, "");
    if (!nextEfforts.includes(fallbackEffort)) {
      setFallbackEffort(nextEfforts.includes("high") ? "high" : (nextEfforts[0] ?? "high"));
    }
  };

  const handleFallbackModelChange = (nextModel: string) => {
    setFallbackModel(nextModel);
    const nextEfforts = getModelEfforts(fallbackModels, nextModel);
    if (!nextEfforts.includes(fallbackEffort)) {
      setFallbackEffort(nextEfforts.includes("high") ? "high" : (nextEfforts[0] ?? "high"));
    }
  };

  const parentOptions = [
    ...(canReparent(nodes, node.id, null)
      ? [{ value: "__root__", label: t("agents.team.root") }]
      : []),
    ...nodes
      .filter((other) => other.id !== node.id && canReparent(nodes, node.id, other.id))
      .map((other) => ({
        value: other.id,
        label: other.role,
      })),
  ];
  const canSave = perms.canEditPlace || perms.canEditSetup || perms.canEditOverrides;

  // A saved setup can be off, which holds the agent back like a pause.
  const setupOff = setupQuery.data?.enabled === false;

  const handleResume = async () => {
    if (setupOff && setupQuery.data && perms.canEditSetup) {
      const { agent_id: _agent, day_tokens_used: _used, ...saved } = setupQuery.data;
      await saveSetup.mutateAsync({ ...saved, enabled: true });
    }
    if (isPaused) await resumeAgent.mutateAsync({ id: node.agent_id, startIssues: false });
  };

  const prevRunnerId = setupQuery.data?.runner_id ?? "";
  const prevRunner = runners.find((r) => r.id === prevRunnerId);

  const commitSave = async (stopRunning = false) => {
    // The setup first: the server refuses it while a job runs that a move would end.
    if (perms.canEditSetup) {
      const input: AgentSetupInput = {
        runner_id: runnerId || null,
        program,
        model: model.trim(),
        effort,
        fallback_program: fallbackProgram,
        fallback_model: fallbackProgram ? fallbackModel.trim() : "",
        fallback_effort: fallbackProgram ? fallbackEffort : "",
        fallback_signed_out: fallbackProgram ? fallbackSignedOut : false,
        repair_model: repairModel.trim(),
        repair_effort: repairEffort,
        instructions,
        wakes,
        works_for: worksFor,
        works_for_agents: worksForAgents,
        own_programs: ownPrograms,
        at_once: Math.max(1, Math.min(8, Number(atOnce) || 1)),
        max_minutes: Math.max(1, Math.min(1440, Number(maxMinutes) || 120)),
        max_job_tokens: parseGroupedInt(maxJobTokens),
        max_day_tokens: parseGroupedInt(maxDayTokens),
        git_name: gitName.trim(),
        git_email: gitEmail.trim(),
        brain_after_web: brainAfterWeb,
        stop_running: stopRunning,
        enabled,
      };
      try {
        await saveSetup.mutateAsync(input);
      } catch (error) {
        if (stopRunning || !(error instanceof ApiError && error.code === "job_running"))
          throw error;
        saveSetup.reset();
        setConfirmMoveOpen(true);
        return;
      }
    }
    if (perms.canEditPlace) {
      const nextParent = parentId === "__root__" ? null : parentId;
      await updateNode.mutateAsync({
        nodeId: node.id,
        patch: {
          role: role.trim() || node.role,
          purpose: purpose.trim(),
          duty,
          ...(nextParent !== node.parent_id ? { parent_id: nextParent } : {}),
        },
      });
    }
  };

  const quietDays = (selectedRunner?.quiet_hours.days ?? [])
    .map((day) => t(`agents.runners.day.${day}`))
    .join(", ");
  const quietSummary = selectedRunner?.quiet_hours.enabled
    ? `${quietDays} ${selectedRunner.quiet_hours.from ?? ""}–${selectedRunner.quiet_hours.to ?? ""}`.trim()
    : t("agents.settings.quietHoursOff");

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <ScrollArea>
        <div className="w-full px-6 py-4 max-md:px-4">
          {!perms.isOwner && (
            <p className="mb-3 text-muted-foreground text-[13px]">
              {t("agents.settings.ownerOnly", { owner: ownerName })}
            </p>
          )}

          <FormRow label={t("agents.settings.name")}>
            <div className="grid grid-cols-2 gap-3 max-sm:grid-cols-1">
              <Input
                value={role}
                disabled={!perms.canEditPlace}
                aria-label={t("agents.settings.role")}
                onChange={(event) => setRole(event.target.value)}
                className={controlHeight}
              />
              <Choice
                label={t("agents.settings.reportsTo")}
                className={`${controlHeight} w-full`}
                disabled={!perms.canEditPlace}
                value={parentId}
                options={
                  parentOptions.length > 0
                    ? parentOptions
                    : [{ value: parentId, label: t("agents.team.root") }]
                }
                onChange={setParentId}
              />
            </div>
          </FormRow>

          <FormRow label={t("agents.team.purpose")}>
            <div className="grid grid-cols-2 gap-3 max-sm:grid-cols-1">
              <Input
                value={purpose}
                disabled={!perms.canEditPlace}
                maxLength={200}
                placeholder={t("agents.team.purposePlaceholder")}
                aria-label={t("agents.team.purpose")}
                onChange={(event) => setPurpose(event.target.value)}
                className={controlHeight}
              />
              <Choice
                label={t("agents.team.duty")}
                className={`${controlHeight} w-full`}
                disabled={!perms.canEditPlace}
                value={duty}
                options={[
                  { value: "auto", label: t("agents.team.duty.auto") },
                  { value: "divides", label: t("agents.team.duty.divides") },
                  { value: "works", label: t("agents.team.duty.works") },
                ]}
                onChange={setDuty}
              />
            </div>
          </FormRow>

          <FormRow label={t("agents.settings.program")}>
            <div className="grid grid-cols-2 gap-3 max-sm:grid-cols-1">
              <Choice
                label={t("agents.settings.program")}
                className={`${controlHeight} w-full`}
                disabled={!perms.canEditSetup}
                value={program}
                options={runnerPrograms.map((item) => ({
                  value: item.value,
                  label: (
                    <span className="flex items-center gap-2 truncate">
                      <ProgramLogo program={item.value} className="size-4 shrink-0" />
                      <span className="truncate">{item.label}</span>
                    </span>
                  ),
                }))}
                onChange={handleProgramChange}
              />
              <Choice
                label={t("agents.settings.runner")}
                className={`${controlHeight} w-full`}
                disabled={!perms.canEditSetup}
                value={runnerId || "__none__"}
                options={[
                  { value: "__none__", label: t("agents.settings.noRunner") },
                  ...runners.map((r) => ({ value: r.id, label: r.name })),
                ]}
                onChange={(val) => setRunnerId(val === "__none__" ? "" : val)}
              />
            </div>
          </FormRow>

          <FormRow label={t("agents.settings.modelAndEffort")}>
            <div className="grid gap-1.5">
              <div className="grid grid-cols-2 gap-3 max-sm:grid-cols-1">
                <ModelPicker
                  value={model}
                  onChange={handleModelChange}
                  models={programModels}
                  disabled={!perms.canEditSetup}
                  className={controlHeight}
                  resetKey={`${node.agent_id}:${runnerId}:${program}`}
                />
                <Choice
                  label={t("agents.settings.effort")}
                  className={`${controlHeight} w-full`}
                  disabled={!perms.canEditSetup}
                  value={effort}
                  options={effortOptions.map((level) => ({
                    value: level,
                    label: effortLabel(level),
                  }))}
                  onChange={setEffort}
                />
              </div>
              {perms.canEditSetup && modelListEmptyReason && (
                <p className="text-muted-foreground text-xs leading-4">
                  {t(`agents.settings.modelList.${modelListEmptyReason}`)}
                </p>
              )}
            </div>
          </FormRow>

          {perms.canReadSetup && (
            <FormRow label={t("agents.settings.repair")}>
              <div className="grid gap-1.5">
                <div className="grid grid-cols-2 gap-3 max-sm:grid-cols-1">
                  <ModelPicker
                    label={t("agents.settings.repairModel")}
                    emptyLabel={t("agents.settings.repairSame")}
                    value={repairModel}
                    onChange={handleRepairModelChange}
                    models={programModels}
                    disabled={!perms.canEditSetup}
                    className={controlHeight}
                    resetKey={`${node.agent_id}:${runnerId}:repair:${program}`}
                  />
                  <Choice
                    label={t("agents.settings.repairEffort")}
                    className={`${controlHeight} w-full`}
                    disabled={!perms.canEditSetup}
                    value={repairEffort || "__same__"}
                    options={[
                      { value: "__same__", label: t("agents.settings.repairSame") },
                      ...repairEffortOptions.map((level) => ({
                        value: level,
                        label: effortLabel(level),
                      })),
                    ]}
                    onChange={(val) => setRepairEffort(val === "__same__" ? "" : val)}
                  />
                </div>
                <p className="text-muted-foreground text-xs leading-4">
                  {t("agents.settings.repairHint")}
                </p>
              </div>
            </FormRow>
          )}

          {perms.canReadSetup && (
            <FormRow label={t("agents.settings.fallback")}>
              <div className="grid gap-2">
                {fallbackProgram === "" ? (
                  <Choice
                    label={t("agents.settings.fallback")}
                    className={`${controlHeight} w-full`}
                    disabled={!perms.canEditSetup}
                    value="__none__"
                    options={[
                      { value: "__none__", label: t("agents.settings.fallbackNone") },
                      ...runnerPrograms.map((item) => ({
                        value: item.value,
                        label: (
                          <span className="flex items-center gap-2 truncate">
                            <ProgramLogo program={item.value} className="size-4 shrink-0" />
                            <span className="truncate">{item.label}</span>
                          </span>
                        ),
                      })),
                    ]}
                    onChange={handleFallbackProgramChange}
                  />
                ) : (
                  <>
                    <div className="grid grid-cols-2 gap-3 max-sm:grid-cols-1">
                      <Choice
                        label={t("agents.settings.fallback")}
                        className={`${controlHeight} w-full`}
                        disabled={!perms.canEditSetup}
                        value={fallbackProgram}
                        options={[
                          { value: "__none__", label: t("agents.settings.fallbackNone") },
                          ...runnerPrograms.map((item) => ({
                            value: item.value,
                            label: (
                              <span className="flex items-center gap-2 truncate">
                                <ProgramLogo program={item.value} className="size-4 shrink-0" />
                                <span className="truncate">{item.label}</span>
                              </span>
                            ),
                          })),
                        ]}
                        onChange={handleFallbackProgramChange}
                      />
                      <ModelPicker
                        label={t("agents.settings.fallbackModel")}
                        value={fallbackModel}
                        onChange={handleFallbackModelChange}
                        models={fallbackModels}
                        disabled={!perms.canEditSetup}
                        className={controlHeight}
                        resetKey={`${node.agent_id}:${runnerId}:fallback:${fallbackProgram}`}
                      />
                    </div>
                    <div className="grid grid-cols-2 items-center gap-3 max-sm:grid-cols-1">
                      <Choice
                        label={t("agents.settings.fallbackEffort")}
                        className={`${controlHeight} w-full`}
                        disabled={!perms.canEditSetup}
                        value={fallbackEffort}
                        options={fallbackEffortOptions.map((level) => ({
                          value: level,
                          label: effortLabel(level),
                        }))}
                        onChange={setFallbackEffort}
                      />
                      <label
                        htmlFor={`${idPrefix}-fallback-signed-out`}
                        className="flex min-h-[34px] cursor-pointer items-center gap-2.5 text-sm leading-5"
                      >
                        <Checkbox
                          id={`${idPrefix}-fallback-signed-out`}
                          checked={fallbackSignedOut}
                          disabled={!perms.canEditSetup || fallbackProgram === program}
                          onCheckedChange={(checked) => setFallbackSignedOut(checked === true)}
                        />
                        <span className="truncate">{t("agents.settings.fallbackSignedOut")}</span>
                      </label>
                    </div>
                    {perms.canEditSetup && fallbackListEmptyReason && (
                      <p className="text-muted-foreground text-xs leading-4">
                        {t(`agents.settings.modelList.${fallbackListEmptyReason}`)}
                      </p>
                    )}
                    {sameFallback && (
                      <p className="text-[var(--tag-amber)] text-xs leading-4">
                        {t("agents.settings.fallbackSameModel")}
                      </p>
                    )}
                  </>
                )}
              </div>
            </FormRow>
          )}

          <FormRow label={t("agents.settings.instructions")}>
            <Textarea
              value={instructions}
              disabled={!perms.canEditSetup}
              onChange={(event) => setInstructions(event.target.value)}
              className="min-h-[118px] text-sm leading-[21px]"
            />
          </FormRow>

          {perms.canReadSetup && (
            <>
              <FormRow label={t("agents.settings.startsWhen")}>
                <div className="grid grid-cols-2 gap-x-3 gap-y-2 pt-1 max-sm:grid-cols-1">
                  {(["assigned", "answered", "mentioned", "comment", "ci"] as const).map((key) => (
                    <label
                      key={key}
                      htmlFor={`${idPrefix}-wake-${key}`}
                      className="flex min-h-[26px] cursor-pointer items-start gap-2.5 text-sm leading-5"
                    >
                      <Checkbox
                        id={`${idPrefix}-wake-${key}`}
                        className="mt-0.5"
                        checked={wakes[key]}
                        disabled={!perms.canEditSetup}
                        onCheckedChange={(checked) =>
                          setWakes((prev) => ({ ...prev, [key]: checked === true }))
                        }
                      />
                      <span>{t(`agents.settings.wake.${key}`)}</span>
                    </label>
                  ))}
                </div>
              </FormRow>

              <FormRow label={t("agents.settings.worksFor")}>
                <Choice
                  label={t("agents.settings.worksFor")}
                  className={`${controlHeight} w-full`}
                  disabled={!perms.canEditSetup}
                  value={worksFor}
                  options={[
                    { value: "owner", label: t("agents.settings.worksFor.owner") },
                    { value: "managers", label: t("agents.settings.worksFor.managers") },
                    { value: "members", label: t("agents.settings.worksFor.members") },
                  ]}
                  onChange={setWorksFor}
                />
              </FormRow>

              {(() => {
                const sameOwnerAgents = members
                  .map((m) => m.user)
                  .filter(
                    (u) =>
                      u.kind === "agent" &&
                      !u.program_of &&
                      u.disabled_at === null &&
                      u.owner_id === node.owner_id &&
                      u.id !== node.agent_id,
                  );
                const groups = [
                  {
                    key: "agents",
                    heading: t("common.group.agents"),
                    items: sameOwnerAgents.filter((u) => u.agent_type === "runner"),
                  },
                  {
                    key: "programs",
                    heading: t("common.group.programs"),
                    // The switch above allows all of them.
                    items: ownPrograms
                      ? []
                      : sameOwnerAgents.filter((u) => u.agent_type !== "runner"),
                  },
                ].filter((group) => group.items.length > 0);
                return (
                  <FormRow label={t("agents.settings.worksForAgents")}>
                    <div className="grid gap-3 pt-1">
                      <label
                        htmlFor={`${idPrefix}-own-programs`}
                        className="flex cursor-pointer items-center justify-between gap-3 text-sm leading-5"
                      >
                        <div className="grid gap-0.5">
                          <span>{t("agents.settings.ownPrograms")}</span>
                          <span className="text-muted-foreground text-xs">
                            {t("agents.settings.ownProgramsHint")}
                          </span>
                        </div>
                        <Switch
                          id={`${idPrefix}-own-programs`}
                          checked={ownPrograms}
                          disabled={!perms.canEditSetup}
                          onCheckedChange={setOwnPrograms}
                        />
                      </label>
                      {groups.length > 0 && (
                        <p className="border-t pt-2.5 text-muted-foreground text-xs">
                          {t("agents.settings.worksForAgentsHint")}
                        </p>
                      )}
                      {groups.map((group) => (
                        <div key={group.key} className="grid gap-1.5">
                          <span className="text-muted-foreground text-xs">{group.heading}</span>
                          <div className="grid grid-cols-2 gap-x-3 gap-y-2 max-sm:grid-cols-1">
                            {group.items.map((other) => (
                              <label
                                key={other.id}
                                htmlFor={`${idPrefix}-wfa-${other.id}`}
                                className="flex min-h-[26px] cursor-pointer items-start gap-2.5 text-sm leading-5"
                              >
                                <Checkbox
                                  id={`${idPrefix}-wfa-${other.id}`}
                                  className="mt-0.5"
                                  checked={worksForAgents.includes(other.id)}
                                  disabled={!perms.canEditSetup}
                                  onCheckedChange={(checked) =>
                                    setWorksForAgents((prev) =>
                                      checked === true
                                        ? prev.includes(other.id)
                                          ? prev
                                          : [...prev, other.id]
                                        : prev.filter((id) => id !== other.id),
                                    )
                                  }
                                />
                                <span className="truncate">{other.name}</span>
                              </label>
                            ))}
                          </div>
                        </div>
                      ))}
                    </div>
                  </FormRow>
                );
              })()}

              <FormRow label={t("agents.settings.limits")}>
                <div className="grid gap-2">
                  <div className="grid grid-cols-2 gap-x-3 gap-y-2.5 max-sm:grid-cols-1">
                    <label htmlFor={`${idPrefix}-at-once`} className="grid gap-1">
                      <span className="text-muted-foreground text-xs">
                        {t("agents.settings.atOnceLabel")}
                      </span>
                      <Choice
                        id={`${idPrefix}-at-once`}
                        className={`${controlHeight} w-full`}
                        disabled={!perms.canEditSetup}
                        value={atOnce}
                        options={[1, 2, 3, 4, 8].map((n) => ({
                          value: String(n),
                          label: t("agents.settings.atOnce", { count: n }),
                        }))}
                        onChange={setAtOnce}
                      />
                    </label>
                    <label htmlFor={`${idPrefix}-max-min`} className="grid gap-1">
                      <span className="text-muted-foreground text-xs">
                        {t("agents.settings.maxMinutesLabel")}
                      </span>
                      <Choice
                        id={`${idPrefix}-max-min`}
                        className={`${controlHeight} w-full`}
                        disabled={!perms.canEditSetup}
                        value={maxMinutes}
                        options={[30, 60, 120, 240, 480].map((n) => ({
                          value: String(n),
                          label: t("agents.settings.maxMinutes", { count: n }),
                        }))}
                        onChange={setMaxMinutes}
                      />
                    </label>
                    <label htmlFor={`${idPrefix}-max-day`} className="grid gap-1">
                      <span className="text-muted-foreground text-xs">
                        {t("agents.settings.maxDayTokens")}
                      </span>
                      <Input
                        id={`${idPrefix}-max-day`}
                        inputMode="numeric"
                        value={maxDayTokens}
                        disabled={!perms.canEditSetup}
                        onChange={(event) => setMaxDayTokens(event.target.value)}
                        onBlur={() => setMaxDayTokens(formatGroupedInt(maxDayTokens))}
                        className={`${controlHeight} tabular-nums`}
                      />
                    </label>
                    <label htmlFor={`${idPrefix}-max-job`} className="grid gap-1">
                      <span className="text-muted-foreground text-xs">
                        {t("agents.settings.maxJobTokens")}
                      </span>
                      <Input
                        id={`${idPrefix}-max-job`}
                        inputMode="numeric"
                        value={maxJobTokens}
                        disabled={!perms.canEditSetup}
                        onChange={(event) => setMaxJobTokens(event.target.value)}
                        onBlur={() => setMaxJobTokens(formatGroupedInt(maxJobTokens))}
                        className={`${controlHeight} tabular-nums`}
                      />
                    </label>
                  </div>
                  {setupQuery.data && setupQuery.data.max_day_tokens > 0 && (
                    <p className="text-muted-foreground text-xs tabular-nums">
                      {t("agents.settings.dayUsed", {
                        used: formatCompact(setupQuery.data.day_tokens_used),
                        limit: formatCompact(setupQuery.data.max_day_tokens),
                      })}
                    </p>
                  )}
                </div>
              </FormRow>

              <FormRow label={t("agents.settings.commitsAs")}>
                <div className="grid grid-cols-2 gap-3 max-sm:grid-cols-1">
                  <Input
                    value={gitName}
                    disabled={!perms.canEditSetup}
                    placeholder={t("agents.settings.gitName")}
                    aria-label={t("agents.settings.gitName")}
                    onChange={(event) => setGitName(event.target.value)}
                    className={controlHeight}
                  />
                  <Input
                    value={gitEmail}
                    disabled={!perms.canEditSetup}
                    placeholder={t("agents.settings.gitEmail")}
                    aria-label={t("agents.settings.gitEmail")}
                    onChange={(event) => setGitEmail(event.target.value)}
                    className={controlHeight}
                  />
                </div>
              </FormRow>

              <FormRow label={t("agents.settings.quietHours")}>
                <div className="flex h-[34px] items-center justify-between gap-3 text-sm">
                  <span className="truncate text-muted-foreground tabular-nums">
                    {quietSummary}
                  </span>
                  <Link
                    to="/settings/runners"
                    className="shrink-0 text-xs underline underline-offset-4 hover:text-foreground"
                  >
                    {t("agents.settings.quietHoursManage")}
                  </Link>
                </div>
              </FormRow>

              <FormRow label={t("agents.settings.brainAfterWeb")}>
                <label
                  htmlFor={`${idPrefix}-brain-after-web`}
                  className="flex cursor-pointer items-start gap-2.5 pt-1 text-sm leading-5"
                >
                  <Checkbox
                    id={`${idPrefix}-brain-after-web`}
                    className="mt-0.5"
                    checked={brainAfterWeb}
                    disabled={!perms.canEditSetup}
                    onCheckedChange={(checked) => setBrainAfterWeb(checked === true)}
                  />
                  <span className="text-muted-foreground text-[13px]">
                    {t("agents.settings.brainAfterWebHint")}
                  </span>
                </label>
              </FormRow>
            </>
          )}

          {Boolean(saveSetup.error || updateNode.error) && (
            <div className="pt-3">
              <FormError error={saveSetup.error ?? updateNode.error} />
            </div>
          )}
        </div>
      </ScrollArea>

      {/* Fixed bottom bar matching D-settings-dark.png / D-settings-light.png */}
      <footer className="flex h-16 shrink-0 items-center border-t">
        <div className="flex w-full items-center gap-2 px-6 max-md:px-4">
          {perms.canRemove && (
            <Button
              type="button"
              variant="outline"
              onClick={onRemove}
              className="text-[var(--tag-red)] hover:text-[var(--tag-red)]"
            >
              {t("agents.settings.removeAgent")}
            </Button>
          )}
          <span className="flex-1" />
          {perms.canPause && (
            <Button
              type="button"
              variant="outline"
              pending={pauseAgent.isPending || resumeAgent.isPending}
              onClick={() =>
                isPaused || setupOff ? void handleResume() : pauseAgent.mutate(node.agent_id)
              }
            >
              {t(isPaused || setupOff ? "agents.settings.resume" : "agents.settings.pause")}
            </Button>
          )}
          {canSave && (
            <Button
              type="button"
              pending={saveSetup.isPending || updateNode.isPending}
              onClick={() => void commitSave()}
            >
              {t("agents.settings.save")}
            </Button>
          )}
        </div>
      </footer>
      <ConfirmDialog
        open={confirmMoveOpen}
        onOpenChange={setConfirmMoveOpen}
        title={t("agents.settings.moveTitle", {
          name: node.agent_name,
          runner: selectedRunner?.name ?? "",
        })}
        description={t(
          prevRunner?.online
            ? "agents.settings.moveDescriptionOnline"
            : "agents.settings.moveDescriptionAway",
          {
            oldRunner: prevRunner?.name ?? "",
            newRunner: selectedRunner?.name ?? "",
          },
        )}
        confirmLabel={t("agents.settings.moveConfirm")}
        destructive={false}
        onConfirm={() => commitSave(true)}
      />
    </div>
  );
}

function FormRow({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex gap-6 py-2 max-sm:flex-col max-sm:gap-1.5">
      <div className="w-[168px] shrink-0 pt-[7px] text-muted-foreground text-sm max-sm:w-auto max-sm:pt-0">
        {label}
      </div>
      <div className="min-w-0 flex-1">{children}</div>
    </div>
  );
}
