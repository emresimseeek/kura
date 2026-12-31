import { Bot } from "lucide-react";
import type { AgentJob, AgentLimitWait, Issue, ProjectTalk, TeamNode } from "@/api/types";
import { findAgentProgram, ProgramLogo } from "@/components/agent-programs";
import { formatElapsed } from "@/features/issues/duration";
import { t } from "@/i18n";
import { formatClockTime, formatCompact } from "@/lib/format";
import { cn } from "@/lib/utils";
import { formatEffortLabel } from "./run-steps";

export type LiveTone = "running" | "waiting" | "idle" | "error";

export interface AgentLiveStatus {
  tone: LiveTone;
  line: string;
  headline?: string;
  meta?: string;
  job: AgentJob | null;
  issue: Issue | null;
}

/** Green halo for running, amber for waiting/queued, red for failed, muted gray for idle. */
export function StatusDot({
  tone,
  pulse = false,
  className,
}: {
  tone: LiveTone;
  pulse?: boolean;
  className?: string;
}) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        "block size-[7px] shrink-0 rounded-full",
        tone === "running" &&
          "bg-[var(--tag-green)] shadow-[0_0_0_3px_color-mix(in_oklab,var(--tag-green)_20%,transparent)]",
        tone === "running" && pulse && "motion-safe:animate-pulse",
        tone === "waiting" && "bg-[var(--tag-amber)]",
        tone === "error" && "bg-[var(--tag-red)]",
        tone === "idle" && "bg-muted-foreground/45",
        className,
      )}
    />
  );
}

/** Square rounded tile showing the agent program logo. */
export function ProgramTile({
  program,
  size = 32,
  className,
}: {
  program: string | null | undefined;
  size?: 24 | 32 | 36 | 40;
  className?: string;
}) {
  const known = findAgentProgram(program);
  const iconSize =
    size === 40 ? "size-5" : size === 36 ? "size-[18px]" : size === 32 ? "size-4" : "size-3.5";
  const boxSize =
    size === 40
      ? "size-10 rounded-[10px]"
      : size === 36
        ? "size-9 rounded-[9px]"
        : size === 32
          ? "size-8 rounded-[10px]"
          : "size-6 rounded-[7px]";
  return (
    <span
      aria-hidden="true"
      className={cn("grid shrink-0 place-items-center bg-muted", boxSize, className)}
    >
      {known ? (
        <ProgramLogo program={known.id} className={iconSize} />
      ) : (
        <Bot className={cn(iconSize, "text-muted-foreground")} />
      )}
    </span>
  );
}

export function programDisplayName(program: string | null | undefined): string {
  return findAgentProgram(program)?.label ?? program ?? t("common.agent");
}

export function jobChoiceText(
  job: Pick<AgentJob, "program" | "model" | "effort" | "choice_reason" | "fallback_reason">,
): string {
  let why = "";
  if (job.fallback_reason === "limit") why = t("agents.run.choice.limit");
  else if (job.fallback_reason === "signed_out") why = t("agents.run.choice.signedOut");
  else if (job.choice_reason === "repair") why = t("agents.run.choice.repair");
  else if (job.choice_reason === "repair_after_fail") why = t("agents.run.choice.repairAfterFail");
  return [
    job.program ? programDisplayName(job.program) : "",
    job.model || "",
    job.effort ? formatEffortLabel(job.effort) : "",
    why,
  ]
    .filter(Boolean)
    .join(" · ");
}

export function jobStateTone(state: AgentJob["state"], runnerAway?: boolean): LiveTone {
  if (runnerAway && (state === "running" || state === "queued")) return "waiting";
  if (state === "running") return "running";
  if (state === "queued" || state === "waiting") return "waiting";
  if (state === "failed") return "error";
  return "idle";
}

export function jobStateLabel(job: AgentJob, now = Date.now()): string {
  if (job.runner_away && (job.state === "running" || job.state === "queued")) {
    return t("agents.state.runnerAway");
  }
  if (job.state === "running" && job.started_at !== null) {
    const seconds = Math.max(0, (now - job.started_at) / 1000);
    if (seconds >= 60) {
      return t("agents.state.workingFor", { time: formatElapsed(seconds) });
    }
  }
  return t(`agents.state.${job.state}`);
}

const knownJobReasons = new Set([
  "assigned",
  "answered",
  "comment",
  "mentioned",
  "ci",
  "message",
  "review",
  "resume",
  "conflict",
  "child_done",
  "child_question",
  "child_failed",
  "lead_waiting",
  "lead_stuck",
  "lead_team_idle",
]);

export function jobReasonLabel(reason: string): string {
  if (knownJobReasons.has(reason)) {
    return t(`agents.run.reason.${reason}` as `agents.run.reason.assigned`);
  }
  return reason;
}

const knownWaitCauses = new Set([
  "signed_out",
  "program_missing",
  "sandbox",
  "limit",
  "day_limit",
  "month_limit",
  "runner_gone",
  "runner_deleted",
  "permissions",
  "leak",
  "repo",
]);

export function jobWaitText(job: Pick<AgentJob, "wait_cause" | "detail">): string {
  if (job.wait_cause) {
    switch (job.wait_cause) {
      case "runner_full": {
        const m = /^(\d+) of (\d+) jobs run on (.+)$/.exec(job.detail);
        if (m?.[1] && m[2] && m[3]) {
          return t("agents.run.wait.runner_full", { used: m[1], limit: m[2], runner: m[3] });
        }
        return t("agents.run.wait.runner_full_other");
      }
      case "agent_full": {
        const m = /^(\d+) of (\d+) jobs run for this agent$/.exec(job.detail);
        if (m?.[1] && m[2]) {
          return t("agents.run.wait.agent_full", { used: m[1], limit: m[2] });
        }
        return job.detail;
      }
      case "project_full": {
        const m = /^(\d+) of (\d+) issues run in this project$/.exec(job.detail);
        if (m?.[1] && m[2]) {
          return t("agents.run.wait.project_full", { used: m[1], limit: m[2] });
        }
        return job.detail;
      }
      case "runner_paused": {
        const m = /^Runner (.+) is paused$/.exec(job.detail);
        if (m?.[1]) return t("agents.run.wait.runner_paused", { runner: m[1] });
        return t("agents.run.wait.runner_paused_other");
      }
      case "runner_away": {
        const m = /^Runner (.+) is away$/.exec(job.detail);
        if (m?.[1]) return t("agents.run.wait.runner_away", { runner: m[1] });
        return t("agents.run.wait.runner_away_other");
      }
      case "quiet_hours": {
        const m = /^Quiet hours on (.+) \(until ([^)]+)\)$/.exec(job.detail);
        if (m?.[1] && m[2]) return t("agents.run.wait.quiet_hours", { runner: m[1], until: m[2] });
        return t("agents.run.wait.quiet_hours_other");
      }
    }
    if (knownWaitCauses.has(job.wait_cause)) {
      return t(`agents.run.wait.${job.wait_cause}` as `agents.run.wait.sandbox`);
    }
  }
  return job.detail;
}

function isOpenJob(job: AgentJob | null | undefined): job is AgentJob {
  return Boolean(
    job && (job.state === "running" || job.state === "waiting" || job.state === "queued"),
  );
}

function pickBestOpenJob(
  a: AgentJob | null | undefined,
  b: AgentJob | null | undefined,
): AgentJob | null {
  const rank = (job: AgentJob | null | undefined) => {
    if (!isOpenJob(job)) return 99;
    if (job.state === "running" && !job.runner_away) return 0;
    if (job.state === "running") return 1;
    if (job.state === "waiting") return 2;
    return 3;
  };
  const ra = rank(a);
  const rb = rank(b);
  if (ra === 99 && rb === 99) return null;
  if (ra < rb) return a ?? null;
  if (rb < ra) return b ?? null;
  if (a && b) return b.created_at > a.created_at ? b : a;
  return a ?? b ?? null;
}

const knownLimitCauses = new Set([
  "day_limit",
  "month_limit",
  "limit",
  "signed_out",
  "program_missing",
  "sandbox",
]);

export function agentLimitLabel(cause: string): string {
  if (knownLimitCauses.has(cause)) {
    return t(`agents.state.limit.${cause}` as "agents.state.limit.day_limit");
  }
  return cause;
}

export function agentLimitWaitParts(
  limit: Pick<AgentLimitWait, "cause" | "used" | "allowed" | "resume_at" | "waiting">,
  now = Date.now(),
): { headline: string; meta?: string; line: string } {
  const head: string[] = [agentLimitLabel(limit.cause)];
  if (limit.used !== undefined && limit.allowed !== undefined) {
    head.push(`${formatCompact(limit.used)}/${formatCompact(limit.allowed)}`);
  }
  const rest: string[] = [];
  if (limit.resume_at !== undefined && limit.resume_at > 0) {
    rest.push(t("agents.state.limit.resumes", { time: formatClockTime(limit.resume_at, now) }));
  }
  if (limit.waiting > 0) {
    rest.push(t("agents.state.limit.waiting", { count: limit.waiting }));
  }
  const headline = head.join(" · ");
  const meta = rest.length > 0 ? rest.join(" · ") : undefined;
  return { headline, meta, line: meta ? `${headline} · ${meta}` : headline };
}

export function agentLimitWaitText(
  limit: Pick<AgentLimitWait, "cause" | "used" | "allowed" | "resume_at" | "waiting">,
  now = Date.now(),
): string {
  return agentLimitWaitParts(limit, now).line;
}

/** Derives the single calm status line for a team node from its jobs and (when no runner) issues. */
export function deriveAgentStatus(
  node: TeamNode,
  talks: readonly ProjectTalk[] | undefined,
  issues: readonly Issue[] | undefined,
  paused: boolean,
  now = Date.now(),
): AgentLiveStatus {
  if (!node.has_setup) {
    return {
      tone: "idle",
      line: t("agents.state.notSetUp"),
      job: null,
      issue: null,
    };
  }
  if (paused || !node.setup_enabled) {
    return {
      tone: "idle",
      line: t("agents.state.paused"),
      job: null,
      issue: null,
    };
  }

  const talk = talks?.find((item) => item.agent_id === node.agent_id);
  const talkJob = talk?.job ?? null;
  const openJob = pickBestOpenJob(node.active_job ?? null, talkJob);

  if (node.limit_wait && openJob?.state !== "running" && !openJob?.runner_away) {
    const jobIssue = openJob?.issue_id
      ? (issues?.find((item) => item.id === openJob.issue_id) ?? null)
      : null;
    const parts = agentLimitWaitParts(node.limit_wait, now);
    return {
      tone: "waiting",
      line: parts.line,
      headline: parts.headline,
      meta: parts.meta,
      job: openJob,
      issue: jobIssue,
    };
  }

  if (openJob) {
    const jobIssue = openJob.issue_id
      ? (issues?.find((item) => item.id === openJob.issue_id) ?? null)
      : null;
    const waitText = jobWaitText(openJob);
    let line: string;
    if (openJob.runner_away && (openJob.state === "running" || openJob.state === "queued")) {
      line = t("agents.state.runnerAway");
    } else if (waitText) {
      line = waitText;
    } else if (openJob.state === "running" && jobIssue) {
      line = jobIssue.title ? `${jobIssue.key}, ${jobIssue.title}` : jobIssue.key;
    } else if ((openJob.state === "queued" || openJob.state === "waiting") && jobIssue) {
      line = t("agents.state.waitsFor", { key: jobIssue.key });
    } else {
      line = jobStateLabel(openJob, now);
    }
    return {
      tone: jobStateTone(openJob.state, openJob.runner_away),
      line,
      job: openJob,
      issue: jobIssue,
    };
  }

  // For runner-backed agents, only open jobs decide whether the agent is working.
  if (!node.has_runner) {
    const activeIssue = issues?.find(
      (issue) =>
        issue.assignee_id === node.agent_id &&
        (issue.agent_state === "working" ||
          issue.agent_state === "waiting" ||
          issue.agent_state === "queued" ||
          issue.agent_state === "quiet"),
    );
    if (activeIssue) {
      if (activeIssue.agent_state === "waiting" || activeIssue.agent_state === "queued") {
        return {
          tone: "waiting",
          line: t("agents.state.waitsFor", { key: activeIssue.key }),
          job: talkJob,
          issue: activeIssue,
        };
      }
      const line = activeIssue.title ? `${activeIssue.key}, ${activeIssue.title}` : activeIssue.key;
      return {
        tone: activeIssue.agent_state === "working" ? "running" : "waiting",
        line,
        job: talkJob,
        issue: activeIssue,
      };
    }
  }

  if (talkJob?.state === "failed") {
    return {
      tone: "error",
      line: jobWaitText(talkJob) || t("agents.state.failed"),
      job: talkJob,
      issue: null,
    };
  }

  return {
    tone: "idle",
    line: t("agents.state.free"),
    job: talkJob,
    issue: null,
  };
}
