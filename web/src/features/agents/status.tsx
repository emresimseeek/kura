import { Bot } from "lucide-react";
import type { AgentJob, Issue, ProjectTalk, TeamNode } from "@/api/types";
import { findAgentProgram, ProgramLogo } from "@/components/agent-programs";
import { formatElapsed } from "@/features/issues/duration";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

export type LiveTone = "running" | "waiting" | "idle" | "error";

export interface AgentLiveStatus {
  tone: LiveTone;
  line: string;
  job: AgentJob | null;
  issue: Issue | null;
}

/** Green halo for running, amber for waiting/queued, red for failed, muted gray for idle. */
export function StatusDot({ tone, className }: { tone: LiveTone; className?: string }) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        "block size-[7px] shrink-0 rounded-full",
        tone === "running" &&
          "bg-[var(--tag-green)] shadow-[0_0_0_3px_color-mix(in_oklab,var(--tag-green)_20%,transparent)]",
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
  size?: 24 | 32 | 40;
  className?: string;
}) {
  const known = findAgentProgram(program);
  const iconSize = size === 40 ? "size-5" : size === 32 ? "size-4" : "size-3.5";
  const boxSize =
    size === 40
      ? "size-10 rounded-[10px]"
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
  if (job.wait_cause && knownWaitCauses.has(job.wait_cause)) {
    return t(`agents.run.wait.${job.wait_cause}` as `agents.run.wait.sandbox`);
  }
  return job.detail;
}

/** Derives the single calm status line for a team node from its talk job and assigned issues. */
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
  const activeIssue = issues?.find(
    (issue) =>
      issue.assignee_id === node.agent_id &&
      (issue.agent_state === "working" ||
        issue.agent_state === "waiting" ||
        issue.agent_state === "queued" ||
        issue.agent_state === "quiet"),
  );

  if (
    talkJob &&
    (talkJob.state === "running" || talkJob.state === "waiting" || talkJob.state === "queued")
  ) {
    const waitText = jobWaitText(talkJob);
    return {
      tone: jobStateTone(talkJob.state, talkJob.runner_away),
      line: waitText || jobStateLabel(talkJob, now),
      job: talkJob,
      issue: activeIssue ?? null,
    };
  }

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
