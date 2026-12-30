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

export type AutomationExampleMissing = "agent" | "agentAccess" | "bugType" | "label" | "status";

export type AutomationExampleDraft = Pick<
  Automation,
  "name" | "enabled" | "trigger" | "condition" | "actions" | "after_rules" | "max_per_hour"
>;

export interface ResolvedAutomationExample {
  id: AutomationExampleId;
  title: string;
  description: string;
  missing: AutomationExampleMissing[];
  missingText: string | null;
  missingBanner: string | null;
  draft: AutomationExampleDraft;
}

const defaultMaxPerHour = 60;

export function isAutomationExampleId(value: string | undefined): value is AutomationExampleId {
  return value !== undefined && (automationExampleIds as readonly string[]).includes(value);
}

function hasWorkspaceWrite(
  member: Pick<Member, "role" | "limited" | "user">,
  project: Pick<ProjectDetail, "visibility" | "members">,
): boolean {
  if (member.role === "viewer") return false;
  const projectMember = project.members.find((pm) => pm.user_id === member.user.id);
  if (projectMember) return projectMember.role !== "viewer";
  if (member.role === "owner" || member.role === "admin") return true;
  return !member.limited && project.visibility !== "private";
}

function canAgentWrite(
  agent: Member,
  project: Pick<ProjectDetail, "visibility" | "members">,
  members: readonly Member[],
): boolean {
  if (!hasWorkspaceWrite(agent, project)) return false;
  if (!agent.user.owner_id) return true;
  const owner = members.find((m) => m.user.id === agent.user.owner_id);
  if (!owner) return true;
  return hasWorkspaceWrite(owner, project);
}

function pickAgent(
  project: Pick<ProjectDetail, "visibility" | "members">,
  members: readonly Member[] | undefined,
): { agentId: string; missing: AutomationExampleMissing | null } {
  if (members === undefined) return { agentId: "assignee", missing: null };
  const activeAgents = members.filter(
    (m) => m.user.kind === "agent" && m.user.disabled_at === null && !m.user.program_of,
  );
  const eligible = activeAgents.filter((m) => canAgentWrite(m, project, members));
  const preferred = eligible.find((m) => isRunnerAgent(m.user)) ?? eligible[0];
  if (preferred) return { agentId: preferred.user.id, missing: null };
  return {
    agentId: "assignee",
    missing: activeAgents.length > 0 ? "agentAccess" : "agent",
  };
}

function formatMissing(missing: readonly AutomationExampleMissing[]): {
  missingText: string | null;
  missingBanner: string | null;
} {
  if (missing.length === 0) return { missingText: null, missingBanner: null };
  const items = missing.map((item) => t(`settings.automations.missing.${item}`)).join(", ");
  return {
    missingText: t("settings.automations.exampleMissing", { items }),
    missingBanner: t("settings.automations.exampleMissingBanner", { items }),
  };
}

function buildExample(
  id: AutomationExampleId,
  project: Pick<ProjectDetail, "visibility" | "members" | "statuses" | "types">,
  labels: readonly Label[] | undefined,
  members: readonly Member[] | undefined,
): ResolvedAutomationExample {
  const missing: AutomationExampleMissing[] = [];
  let trigger: AutomationTrigger;
  let condition: Record<string, string> = {};
  let actions: AutomationAction[];

  switch (id) {
    case "urgent-bug-agent": {
      const bugType = project.types.find((type) => type.name.toLowerCase() === "bug");
      const agent = pickAgent(project, members);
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

  const { missingText, missingBanner } = formatMissing(missing);
  return {
    id,
    title: t(`settings.automations.example.${id}.title`),
    description: t(`settings.automations.example.${id}.description`),
    missing,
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

export function resolveAutomationExamples(input: {
  project: Pick<ProjectDetail, "visibility" | "members" | "statuses" | "types">;
  labels: readonly Label[] | undefined;
  members: readonly Member[] | undefined;
}): ResolvedAutomationExample[] {
  return automationExampleIds.map((id) =>
    buildExample(id, input.project, input.labels, input.members),
  );
}

export function resolveAutomationExample(
  id: AutomationExampleId,
  input: {
    project: Pick<ProjectDetail, "visibility" | "members" | "statuses" | "types">;
    labels: readonly Label[] | undefined;
    members: readonly Member[] | undefined;
  },
): ResolvedAutomationExample {
  return buildExample(id, input.project, input.labels, input.members);
}
