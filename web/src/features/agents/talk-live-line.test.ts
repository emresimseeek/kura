import { describe, expect, it } from "vitest";
import type { AgentJob, Issue, JobStep, ProjectTalk, TalkWaiter, TeamNode } from "@/api/types";
import { setLocale, t } from "@/i18n";
import { deriveAgentStatus } from "./status";
import {
  formatLiveElapsed,
  liveAnswerText,
  liveLineText,
  waitingAgentNames,
  waitingLineText,
} from "./talk-live-line";

function makeJob(overrides: Partial<AgentJob> = {}): AgentJob {
  return {
    id: "j1",
    agent_id: "a1",
    issue_id: null,
    talk_id: "t1",
    project_id: "p1",
    runner_id: "r1",
    program: "claude code",
    reason: "message",
    state: "running",
    attempt: 1,
    detail: "",
    not_before: null,
    created_at: 10_000,
    started_at: 10_000,
    ended_at: null,
    tokens_used: 0,
    cache_read_tokens: 0,
    runner_away: false,
    brain: {
      role_bytes: 0,
      common_bytes: 0,
      project_bytes: 0,
      task_bytes: 0,
      skills_bytes: 0,
      total_bytes: 0,
      new_session: false,
      outside: false,
      turn_ran: false,
      turn_input: 0,
      turn_cache_write: 0,
      turn_cache_read: 0,
      turn_output: 0,
      turn_tokens: 0,
    },
    ...overrides,
  };
}

function makeNode(overrides: Partial<TeamNode> = {}): TeamNode {
  return {
    id: "n1",
    project_id: "p1",
    team_of: "u1",
    role: "Developer",
    purpose: "",
    duty: "auto",
    effective_duty: "works",
    has_children: false,
    agent_id: "a1",
    agent_name: "Dev",
    owner_id: "u1",
    parent_id: null,
    position: 0,
    program: null,
    model: null,
    effort: null,
    instructions: null,
    created_at: 1,
    updated_at: 1,
    effective_program: "claude code",
    effective_model: "opus",
    effective_effort: "high",
    effective_instructions: "",
    has_setup: true,
    setup_enabled: true,
    has_runner: true,
    tokens_today: 0,
    ...overrides,
  };
}

function makeStep(overrides: Partial<JobStep> & { seq: number }): JobStep {
  return {
    job_id: "j1",
    attempt: 1,
    kind: "tool",
    title: "",
    body: "",
    at: 10_000 + overrides.seq * 1_000,
    ms: 0,
    ...overrides,
  };
}

describe("liveLineText", () => {
  it("shows optimistic sending, queued, waiting, runner away, signed out, and running elapsed states", () => {
    setLocale("en");
    expect(liveLineText({ job: null, steps: [], sending: true, now: 22_000, translate: t })).toBe(
      "Sending…",
    );
    expect(
      liveLineText({
        job: makeJob({ state: "queued" }),
        steps: [],
        sending: false,
        now: 22_000,
        translate: t,
      }),
    ).toBe("Waiting for a place");
    expect(
      liveLineText({
        job: makeJob({ state: "waiting", wait_cause: "signed_out" }),
        steps: [],
        sending: false,
        now: 22_000,
        translate: t,
      }),
    ).toBe("Program is signed out on this runner.");
    expect(
      liveLineText({
        job: makeJob({ state: "running", runner_away: true }),
        steps: [],
        sending: false,
        now: 22_000,
        translate: t,
      }),
    ).toBe("Runner away");
    expect(
      liveLineText({
        job: makeJob({ state: "running", started_at: 10_000 }),
        steps: [
          makeStep({
            seq: 1,
            kind: "tool",
            title: "mcp__kura__get_task",
            body: `{"task_id":"KUR-145"}`,
          }),
        ],
        sending: false,
        now: 22_000,
        translate: t,
      }),
    ).toBe("Working for 12 s · Reading KUR-145");
    expect(formatLiveElapsed(10_000, 22_000)).toBe("12 s");
    expect(formatLiveElapsed(10_000, 75_000)).toBe("1 minute");
  });

  it("extracts streaming answer text after the last tool step", () => {
    const steps: JobStep[] = [
      makeStep({ seq: 1, kind: "text", body: "Looking into it.", at: 100 }),
      makeStep({ seq: 2, kind: "tool", title: "Read: a.ts", at: 200 }),
      makeStep({ seq: 3, kind: "text", body: "Answer ", at: 300 }),
      makeStep({ seq: 4, kind: "text", body: "chunk.", at: 300 }),
    ];
    expect(liveAnswerText(steps)).toBe("Answer chunk.");
  });
});

describe("waitingLineText", () => {
  const makeWaiter = (overrides: Partial<TalkWaiter> & { id: string }): TalkWaiter => ({
    agent_id: "h1",
    agent_name: "Helium-1",
    issue_id: "i1",
    issue_key: "KUR-1",
    since: 10_000,
    ...overrides,
  });

  it("formats one, several, and duplicate agents in English and Turkish", () => {
    setLocale("en");
    expect(waitingLineText([], t)).toBe("");
    expect(waitingLineText([makeWaiter({ id: "w1" })], t)).toBe("Waiting for Helium-1");
    expect(
      waitingLineText(
        [
          makeWaiter({ id: "w1", agent_id: "h1", agent_name: "Helium-1", issue_key: "KUR-1" }),
          makeWaiter({ id: "w2", agent_id: "h2", agent_name: "Helium-2", issue_key: "KUR-2" }),
        ],
        t,
      ),
    ).toBe("Waiting for Helium-1 and Helium-2");
    expect(
      waitingLineText(
        [
          makeWaiter({ id: "w1", agent_id: "h1", agent_name: "Helium-1", issue_key: "KUR-1" }),
          makeWaiter({ id: "w2", agent_id: "h2", agent_name: "Helium-2", issue_key: "KUR-2" }),
          makeWaiter({ id: "w3", agent_id: "h3", agent_name: "Helium-3", issue_key: "KUR-3" }),
        ],
        t,
      ),
    ).toBe("Waiting for Helium-1, Helium-2, and Helium-3");
    // Same agent waiting on two issues is listed once.
    const dupes = [
      makeWaiter({ id: "w1", agent_id: "h1", agent_name: "Helium-1", issue_id: "i1" }),
      makeWaiter({ id: "w2", agent_id: "h1", agent_name: "Helium-1", issue_id: "i2" }),
    ];
    expect(waitingAgentNames(dupes, t)).toEqual(["Helium-1"]);
    expect(waitingLineText(dupes, t)).toBe("Waiting for Helium-1");

    setLocale("tr");
    expect(waitingLineText([makeWaiter({ id: "w1" })], t)).toBe("Helium-1 bekleniyor");
    expect(
      waitingLineText(
        [
          makeWaiter({ id: "w1", agent_id: "h1", agent_name: "Helium-1" }),
          makeWaiter({ id: "w2", agent_id: "h2", agent_name: "Helium-2" }),
        ],
        t,
      ),
    ).toBe("Helium-1 ve Helium-2 bekleniyor");
    setLocale("en");
  });
});

describe("deriveAgentStatus", () => {
  const reviewIssue = {
    id: "i1",
    key: "KUR-10",
    title: "Fix sidebar",
    assignee_id: "a1",
    agent_state: "working",
  } as Issue;

  it("treats runner-backed agent as free when jobs are done even if issue stays in review/working", () => {
    const doneTalk: ProjectTalk = {
      id: "t1",
      project_id: "p1",
      agent_id: "a1",
      agent_name: "Dev",
      unread: false,
      open_questions: 0,
      has_setup: true,
      created_at: 1,
      updated_at: 2,
      job: makeJob({ state: "done", ended_at: 20_000 }),
      waiting_for: [],
    };
    const status = deriveAgentStatus(
      makeNode({ has_runner: true }),
      [doneTalk],
      [reviewIssue],
      false,
      25_000,
    );
    expect(status.tone).toBe("idle");
    expect(status.line).toBe("Free");
  });

  it("shows running issue job when runner-backed agent works on an issue", () => {
    const activeJob = makeJob({ id: "j2", issue_id: "i1", talk_id: null, state: "running" });
    const status = deriveAgentStatus(
      makeNode({ has_runner: true, active_job: activeJob }),
      [],
      [reviewIssue],
      false,
      25_000,
    );
    expect(status.tone).toBe("running");
    expect(status.line).toBe("KUR-10, Fix sidebar");
  });

  it("falls back to issue agent_state when agent has no runner", () => {
    const status = deriveAgentStatus(
      makeNode({ has_runner: false }),
      [],
      [reviewIssue],
      false,
      25_000,
    );
    expect(status.tone).toBe("running");
    expect(status.line).toBe("KUR-10, Fix sidebar");
  });

  it("shows limit wait instead of free, omitting numbers when hidden for other owners", () => {
    const now = Date.UTC(2026, 11, 25, 20, 0, 0);
    const resumeAt = Date.UTC(2026, 11, 25, 21, 0, 0);
    const queuedJob = makeJob({ id: "j-q", state: "queued", wait_cause: "day_limit" });
    const own = deriveAgentStatus(
      makeNode({
        has_runner: true,
        active_job: queuedJob,
        limit_wait: {
          cause: "day_limit",
          used: 150,
          allowed: 150,
          resume_at: resumeAt,
          waiting: 6,
        },
      }),
      [],
      [],
      false,
      now,
    );
    expect(own.tone).toBe("waiting");
    expect(own.line).toContain("Daily token limit");
    expect(own.line).toContain("150/150");
    expect(own.line).toContain("6 waiting");

    const other = deriveAgentStatus(
      makeNode({
        has_runner: true,
        active_job: queuedJob,
        limit_wait: { cause: "day_limit", resume_at: resumeAt, waiting: 6 },
      }),
      [],
      [],
      false,
      now,
    );
    expect(other.tone).toBe("waiting");
    expect(other.line).toContain("Daily token limit");
    expect(other.line).not.toContain("150/150");
    expect(other.line).toContain("6 waiting");
  });
});
