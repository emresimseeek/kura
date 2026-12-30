import type {
  Automation,
  AutomationAction,
  AutomationTrigger,
  Label,
  Member,
  ProjectDetail,
} from "@/api/types";
import { t } from "@/i18n";
import { isRunnerAgent } from "@/lib/person";

export const automationExampleIds = [
  "urgent-bug-agent",
  "overdue-notify-managers",
  "weekly-issue",
  "status-add-label",
] as const;

export type AutomationExampleId = (typeof automationExampleIds)[number];

export type AutomationExampleMissing =
  | "agent"
  | "agentAccess"
  | "agentRunner"
  | "bugType"
  | "label"
  | "status";

export type AutomationExampleDraft = Pick<
  Automation,
  "name" | "enabled" | "trigger" | "condition" | "actions" | "after_rules" | "max_per_hour"
>;

export type AutomationExampleProject = Pick<
  ProjectDetail,
  "visibility" | "members" | "statuses" | "types" | "agents_run"
>;

export interface ResolvedAutomationExample {
  id: AutomationExampleId;
  title: string;
  description: string;
  missing: AutomationExampleMissing[];
  agentsOff: boolean;
  unresolvedAgent: boolean;
  unresolvedLabel: boolean;
  missingText: string | null;
  missingBanner: string | null;
  draft: AutomationExampleDraft;
}

const defaultMaxPerHour = 60;

export function isAutomationExampleId(value: string | undefined): value is AutomationExampleId {
  return value !== undefined && (automationExampleIds as readonly string[]).includes(value);
}

// Mirrors levelSQL in internal/service/access.go: workspace owners and admins get level 3
// before project role or limited checks run.
function hasWorkspaceWrite(
  member: Pick<Member, "role" | "limited" | "user">,
  project: Pick<ProjectDetail, "visibility" | "members">,
): boolean {
  if (member.role === "owner" || member.role === "admin") return true;
  const projectMember = project.members.find((pm) => pm.user_id === member.user.id);
  if (!projectMember && (member.limited || project.visibility === "private")) return false;
  if (member.role === "viewer" || projectMember?.role === "viewer") return false;
  return true;
}

function canAgentWrite(
  agent: Member,
  project: Pick<ProjectDetail, "visibility" | "members">,
  members: readonly Member[],
): boolean {
  if (!hasWorkspaceWrite(agent, project)) return false;
  if (!agent.user.owner_id) return false;
  const owner = members.find((m) => m.user.id === agent.user.owner_id);
  if (!owner) return false;
  return hasWorkspaceWrite(owner, project);
}

// Members() omits works_for, so only the signed-in person's own active runner agents are
// guaranteed to pass checkPlannedAgent on Create and have a runner setup that starts them.
function pickAgent(
  project: Pick<ProjectDetail, "visibility" | "members">,
  members: readonly Member[] | undefined,
  meId: string,
): { agentId: string; missing: AutomationExampleMissing | null } {
  if (members === undefined) return { agentId: "assignee", missing: null };
  const ownRunners = members.filter(
    (m) =>
      m.user.kind === "agent" &&
      m.user.disabled_at === null &&
      !m.user.program_of &&
      Boolean(meId) &&
      m.user.owner_id === meId &&
      isRunnerAgent(m.user),
  );
  const writable = ownRunners.filter((m) => canAgentWrite(m, project, members));
  const withRunner = writable.filter((m) => Boolean(m.runner?.state));
  const preferred = withRunner.find((m) => m.runner?.state !== "paused") ?? withRunner[0];
  if (preferred) return { agentId: preferred.user.id, missing: null };
  if (writable.length > 0) return { agentId: "assignee", missing: "agentRunner" };
  return {
    agentId: "assignee",
    missing: ownRunners.length > 0 ? "agentAccess" : "agent",
  };
}

function formatMissing(
  missing: readonly AutomationExampleMissing[],
  agentsOff: boolean,
): {
  missingText: string | null;
  missingBanner: string | null;
} {
  const items = missing.map((item) => t(`settings.automations.missing.${item}`)).join(", ");
  const missingPart =
    missing.length > 0 ? t("settings.automations.exampleMissing", { items }) : null;
  const offPart = agentsOff ? t("settings.automations.exampleAgentsOff") : null;
  const missingText =
    missingPart && offPart ? `${missingPart}. ${offPart}` : (missingPart ?? offPart);

  const missingBannerPart =
    missing.length > 0 ? t("settings.automations.exampleMissingBanner", { items }) : null;
  const offBannerPart = agentsOff ? t("settings.automations.exampleAgentsOffBanner") : null;
  const missingBanner =
    missingBannerPart && offBannerPart
      ? `${missingBannerPart} ${offPart}`
      : (missingBannerPart ?? offBannerPart);

  return { missingText, missingBanner };
}

function buildExample(
  id: AutomationExampleId,
  project: AutomationExampleProject,
  labels: readonly Label[] | undefined,
  members: readonly Member[] | undefined,
  meId: string,
): ResolvedAutomationExample {
  const missing: AutomationExampleMissing[] = [];
  let agentsOff = false;
  let unresolvedAgent = false;
  let unresolvedLabel = false;
  let trigger: AutomationTrigger;
  let condition: Record<string, string> = {};
  let actions: AutomationAction[];

  switch (id) {
    case "urgent-bug-agent": {
      const bugType = project.types.find((type) => type.name.toLowerCase() === "bug");
      const agent = pickAgent(project, members, meId);
      unresolvedAgent = members === undefined;
      agentsOff = !project.agents_run;
      if (agent.missing) missing.push(agent.missing);
      if (!bugType) missing.push("bugType");
      trigger = { on: "issue.created" };
      condition = {
        priority: "urgent",
        ...(bugType ? { type_id: bugType.id } : {}),
      };
      actions = [{ do: "start_agent", agent_id: agent.agentId }];
      break;
    }
    case "overdue-notify-managers": {
      trigger = { on: "issue.overdue" };
      actions = [
        {
          do: "notify",
          to: ["managers"],
          text: t("settings.automations.example.overdue-notify-managers.text", { key: "{{key}}" }),
        },
      ];
      break;
    }
    case "weekly-issue": {
      trigger = { on: "schedule", every: "1w:mon", time: "09:00" };
      actions = [
        {
          do: "create_issue",
          title: t("settings.automations.example.weekly-issue.issueTitle", { date: "{{date}}" }),
        },
      ];
      break;
    }
    case "status-add-label": {
      const targetStatus =
        project.statuses.find((status) => status.category === "in_progress") ??
        project.statuses.find((status) => status.category !== "backlog") ??
        project.statuses[0];
      const firstLabel = labels?.[0];
      unresolvedLabel = labels === undefined;
      if (labels !== undefined && !firstLabel) missing.push("label");
      if (!targetStatus) missing.push("status");
      trigger = {
        on: "issue.changed",
        field: "status_id",
        ...(targetStatus ? { to: [targetStatus.id] } : {}),
      };
      actions = [
        {
          do: "set",
          ...(firstLabel ? { add_label_ids: [firstLabel.id] } : {}),
        },
      ];
      break;
    }
  }

  const { missingText, missingBanner } = formatMissing(missing, agentsOff);
  return {
    id,
    title: t(`settings.automations.example.${id}.title`),
    description: t(`settings.automations.example.${id}.description`),
    missing,
    agentsOff,
    unresolvedAgent,
    unresolvedLabel,
    missingText,
    missingBanner,
    draft: {
      name: t(`settings.automations.example.${id}.name`),
      enabled: false,
      trigger,
      condition,
      actions,
      after_rules: false,
      max_per_hour: defaultMaxPerHour,
    },
  };
}

/** Computes the example warning banner against the initial draft snapshot and live form fields. */
export function activeExampleMissingBanner(input: {
  initial: Pick<
    ResolvedAutomationExample,
    "id" | "missing" | "unresolvedAgent" | "unresolvedLabel"
  >;
  trigger: AutomationTrigger;
  knownCond: Partial<Record<string, string>>;
  actions: readonly AutomationAction[];
  project: Pick<ProjectDetail, "visibility" | "members" | "agents_run">;
  labels: readonly Label[] | undefined;
  members: readonly Member[] | undefined;
  meId: string;
}): string | null {
  const { initial, trigger, knownCond, actions, project, labels, members, meId } = input;
  const missing: AutomationExampleMissing[] = [];
  let agentsOff = false;

  const startAgentActions = actions.filter((action) => action.do === "start_agent");
  if (initial.id === "urgent-bug-agent") {
    if (startAgentActions.length > 0) {
      agentsOff = !project.agents_run;
      const stillUnfilled = startAgentActions.every((action) => action.agent_id === "assignee");
      if (stillUnfilled) {
        const initialAgentMissing = initial.missing.find(
          (item) => item === "agent" || item === "agentAccess" || item === "agentRunner",
        );
        if (initialAgentMissing) {
          missing.push(initialAgentMissing);
        } else if (initial.unresolvedAgent && members !== undefined) {
          const picked = pickAgent(project, members, meId);
          if (picked.missing) missing.push(picked.missing);
        }
      }
    }
    if (
      initial.missing.includes("bugType") &&
      trigger.on === "issue.created" &&
      !knownCond.type_id
    ) {
      missing.push("bugType");
    }
  }

  if (initial.id === "status-add-label") {
    const setActions = actions.filter((action) => action.do === "set");
    const hasLabel = setActions.some((action) => (action.add_label_ids?.length ?? 0) > 0);
    if (setActions.length > 0 && !hasLabel) {
      if (initial.missing.includes("label")) {
        missing.push("label");
      } else if (initial.unresolvedLabel && labels !== undefined && labels.length === 0) {
        missing.push("label");
      }
    }
    if (
      initial.missing.includes("status") &&
      trigger.on === "issue.changed" &&
      trigger.field === "status_id" &&
      !trigger.to?.length
    ) {
      missing.push("status");
    }
  }

  return formatMissing(missing, agentsOff).missingBanner;
}

export function resolveAutomationExamples(input: {
  project: AutomationExampleProject;
  labels: readonly Label[] | undefined;
  members: readonly Member[] | undefined;
  meId: string;
}): ResolvedAutomationExample[] {
  return automationExampleIds.map((id) =>
    buildExample(id, input.project, input.labels, input.members, input.meId),
  );
}

export function resolveAutomationExample(
  id: AutomationExampleId,
  input: {
    project: AutomationExampleProject;
    labels: readonly Label[] | undefined;
    members: readonly Member[] | undefined;
    meId: string;
  },
): ResolvedAutomationExample {
  return buildExample(id, input.project, input.labels, input.members, input.meId);
}
