import type { Notification } from "@/api/types";
import { setLocale } from "@/i18n";
import { formatBytes } from "@/lib/format";
import {
  gitNotice,
  noticeText,
  notificationText,
  notificationTitle,
  runnerNotice,
} from "./notification-text";

const now = Date.UTC(2026, 0, 15, 9);

function makeNotice(
  kind: string,
  details?: Notification["details"],
  title = "Server title",
): Notification {
  return {
    id: `n-${kind}`,
    event: {
      id: `n-${kind}`,
      workspace_id: "",
      project_id: null,
      issue_id: null,
      page_id: null,
      actor_id: null,
      via: "system",
      kind,
      field: "",
      old_value: null,
      new_value: null,
      created_at: now,
    },
    actor: null,
    title,
    read_at: null,
    created_at: now,
    details,
  };
}

afterEach(() => {
  setLocale("en");
});

describe("runner notices", () => {
  it("formats titles and details in English for all five kinds", () => {
    const signedOutDetails = {
      runner_id: "r-1",
      runner: "laptop",
      program: "codex",
      detail: "Waiting: codex is signed out on this runner",
    };
    const signedOut = makeNotice("runner.signed_out", signedOutDetails);
    expect(notificationTitle(signedOut)).toBe("A program on a runner is signed out");
    expect(noticeText(signedOutDetails, signedOut.event.kind)).toBe(
      "Codex on laptop · Sign in again",
    );

    const signedOutCustomDetails = {
      runner_id: "r-1",
      runner: "box",
      program: "codex",
      detail: "Token expired",
    };
    const signedOutCustom = makeNotice("runner.signed_out", signedOutCustomDetails);
    expect(noticeText(signedOutCustomDetails, signedOutCustom.event.kind)).toBe(
      "Codex on box · Token expired",
    );

    const awayOneDetails = { runner_id: "r-1", runner: "laptop", jobs: 1 };
    const awayOne = makeNotice("runner.away", awayOneDetails);
    expect(notificationTitle(awayOne)).toBe("A runner has not been seen for 15 minutes");
    expect(noticeText(awayOneDetails, awayOne.event.kind)).toBe("laptop · 1 open job");

    const awayManyDetails = { runner_id: "r-1", runner: "laptop", jobs: 3 };
    const awayMany = makeNotice("runner.away", awayManyDetails);
    expect(noticeText(awayManyDetails, awayMany.event.kind)).toBe("laptop · 3 open jobs");

    const diskLowDetails = { runner_id: "r-1", runner: "laptop" };
    const diskLow = makeNotice("runner.disk_low", diskLowDetails);
    expect(notificationTitle(diskLow)).toBe("Disk space is low on a runner");
    expect(noticeText(diskLowDetails, diskLow.event.kind)).toBe("laptop · Free disk space");

    const unpushedDetails = {
      runner_id: "r-1",
      runner: "laptop",
      issue_key: "APP-12",
      reason: "uncommitted changes",
      bytes: 1536,
    };
    const unpushed = makeNotice("runner.unpushed", unpushedDetails);
    expect(notificationTitle(unpushed)).toBe("Work on a runner has not been pushed");
    expect(noticeText(unpushedDetails, unpushed.event.kind)).toBe(
      `laptop · APP-12 · Uncommitted changes · ${formatBytes(1536)}`,
    );
    expect(
      noticeText(
        {
          runner_id: "r-1",
          runner: "laptop",
          issue_key: "APP-13",
          reason: "unpushed commits",
          bytes: 3072,
        },
        "runner.unpushed",
      ),
    ).toBe(`laptop · APP-13 · Unpushed commits · ${formatBytes(3072)}`);
    expect(
      noticeText(
        {
          runner_id: "r-1",
          runner: "laptop",
          issue_key: "APP-14",
          reason: "local changes",
          bytes: 1536,
        },
        "runner.unpushed",
      ),
    ).toBe(`laptop · APP-14 · Local changes · ${formatBytes(1536)}`);
    expect(
      noticeText(
        {
          runner_id: "r-1",
          runner: "laptop",
          issue_key: "APP-15",
          reason: "cannot scan worktree",
          bytes: 1536,
        },
        "runner.unpushed",
      ),
    ).toBe(`laptop · APP-15 · cannot scan worktree · ${formatBytes(1536)}`);

    const brainDetails = {
      agent_id: "agent-1",
      change_id: "chg-1",
      title: "Prefer vitest",
      project_id: "project-1",
    };
    const brain = makeNotice("runner.brain_pending", brainDetails);
    expect(notificationTitle(brain)).toBe("A brain change waits for approval");
    expect(noticeText(brainDetails, brain.event.kind)).toBe("Prefer vitest");

    const brainEmptyDetails = {
      agent_id: "agent-1",
      change_id: "chg-1",
      title: "",
    };
    const brainEmpty = makeNotice("runner.brain_pending", brainEmptyDetails);
    expect(noticeText(brainEmptyDetails, brainEmpty.event.kind)).toBe("Accept or reject");

    const limitDetails = {
      agent_id: "agent-1",
      agent: "LeadBot",
      project_id: "project-1",
      cause: "day_limit",
      used: 150,
      allowed: 150,
      resume_at: now + 3_600_000,
      waiting: 6,
    };
    const limitNotice = makeNotice("runner.limit_reached", limitDetails);
    expect(notificationTitle(limitNotice)).toBe("An agent waits at its limit");
    expect(noticeText(limitDetails, limitNotice.event.kind)).toContain(
      "LeadBot · Daily token limit · 150/150",
    );
    expect(noticeText(limitDetails, limitNotice.event.kind)).toContain("6 waiting");
  });

  it("formats titles and details in Turkish for all five kinds", () => {
    setLocale("tr");

    expect(
      notificationTitle(
        makeNotice("runner.signed_out", {
          runner_id: "r-1",
          runner: "laptop",
          program: "codex",
          detail: "Waiting: codex is signed out on this runner",
        }),
      ),
    ).toBe("Bir runner'daki program çıkış yapmış");
    expect(
      noticeText(
        {
          runner_id: "r-1",
          runner: "laptop",
          program: "codex",
          detail: "Waiting: codex is signed out on this runner",
        },
        "runner.signed_out",
      ),
    ).toBe("laptop üzerinde Codex · Yeniden giriş yap");

    expect(notificationTitle(makeNotice("runner.away", { runner: "laptop", jobs: 2 }))).toBe(
      "Bir runner 15 dakikadır görünmüyor",
    );
    expect(noticeText({ runner: "laptop", jobs: 2 }, "runner.away")).toBe("laptop · 2 açık job");

    expect(notificationTitle(makeNotice("runner.disk_low", { runner: "laptop" }))).toBe(
      "Bir runner'da disk alanı az",
    );
    expect(noticeText({ runner: "laptop" }, "runner.disk_low")).toBe("laptop · Disk alanı aç");

    expect(
      notificationTitle(makeNotice("runner.unpushed", { runner: "laptop", issue_key: "APP-12" })),
    ).toBe("Bir runner'daki iş push edilmemiş");
    expect(
      noticeText(
        { runner: "laptop", issue_key: "APP-12", reason: "uncommitted changes", bytes: 1536 },
        "runner.unpushed",
      ),
    ).toBe(`laptop · APP-12 · Commit edilmemiş değişiklikler · ${formatBytes(1536)}`);
    expect(
      noticeText(
        { runner: "laptop", issue_key: "APP-13", reason: "unpushed commits", bytes: 3072 },
        "runner.unpushed",
      ),
    ).toBe(`laptop · APP-13 · Push edilmemiş commit'ler · ${formatBytes(3072)}`);
    expect(
      noticeText(
        { runner: "laptop", issue_key: "APP-14", reason: "local changes", bytes: 1536 },
        "runner.unpushed",
      ),
    ).toBe(`laptop · APP-14 · Local değişiklikler · ${formatBytes(1536)}`);
    expect(
      noticeText(
        { runner: "laptop", issue_key: "APP-15", reason: "cannot scan worktree", bytes: 1536 },
        "runner.unpushed",
      ),
    ).toBe(`laptop · APP-15 · cannot scan worktree · ${formatBytes(1536)}`);
    expect(
      noticeText({ runner: "laptop", issue_key: "APP-16", bytes: 1536 }, "runner.unpushed"),
    ).toBe(`laptop · APP-16 · ${formatBytes(1536)}`);

    expect(
      notificationTitle(
        makeNotice("runner.brain_pending", { agent_id: "a-1", change_id: "c-1", title: "Note" }),
      ),
    ).toBe("Bir brain değişikliği onay bekliyor");
    expect(
      noticeText({ agent_id: "a-1", change_id: "c-1", title: "" }, "runner.brain_pending"),
    ).toBe("Kabul et veya reddet");

    expect(
      notificationTitle(
        makeNotice("runner.limit_reached", {
          agent_id: "a-1",
          agent: "LeadBot",
          cause: "day_limit",
          waiting: 6,
        }),
      ),
    ).toBe("Bir agent limitine ulaştı ve bekliyor");
    expect(
      noticeText(
        {
          agent_id: "a-1",
          agent: "LeadBot",
          cause: "day_limit",
          used: 150,
          allowed: 150,
          waiting: 6,
        },
        "runner.limit_reached",
      ),
    ).toBe("LeadBot · Günlük token limiti · 150/150 · 6 bekliyor");
  });

  it("handles missing fields and never treats runner notices as GitHub, backup, or version notices", () => {
    expect(noticeText({ runner: "box" })).toBe("box");
    expect(noticeText({}, "runner.disk_low")).toBe("Free disk space");
    expect(
      noticeText({ runner: "box", issue_key: "APP-1", reason: "   " }, "runner.unpushed"),
    ).toBe("box · APP-1");
    expect(noticeText({ runner: "box", issue_key: "APP-2", reason: "uncommitted changes" })).toBe(
      "box · APP-2 · Uncommitted changes",
    );

    const weirdDetails = {
      name: "should-not-match",
      workspace_id: "ws-1",
      workspace: "Acme",
    };
    const weirdRunner = makeNotice("runner.disk_low", weirdDetails);
    expect(gitNotice(weirdRunner)).toBeUndefined();
    expect(runnerNotice(weirdRunner)).toBeUndefined();
    expect(noticeText(weirdDetails, weirdRunner.event.kind)).toBe("");

    const gitDetails = {
      name: "Acme App",
      workspace_id: "ws-1",
      workspace: "Acme",
    };
    const git = makeNotice("git.expired", gitDetails);
    expect(gitNotice(git)).toEqual(gitDetails);
    expect(runnerNotice(git)).toBeUndefined();
    expect(noticeText(gitDetails, git.event.kind)).toBe("Acme App · Acme");

    const backupDetails = {
      place: "disk" as const,
      name: "daily",
      problem: "failed" as const,
    };
    const backup = makeNotice("backup.failed", backupDetails);
    expect(runnerNotice(backup)).toBeUndefined();
    expect(noticeText(backupDetails, backup.event.kind)).toBe(
      "The last attempt failed · Folder daily",
    );

    const versionDetails = {
      version: "2.4.0",
      url: "https://example.com",
    };
    const version = makeNotice("version.security", versionDetails);
    expect(runnerNotice(version)).toBeUndefined();
    expect(noticeText(versionDetails, version.event.kind)).toBe("Version 2.4.0 is out");

    const diskLow = makeNotice("runner.disk_low", { runner_id: "r-1", runner: "box" });
    expect(gitNotice(diskLow)).toBeUndefined();
    expect(runnerNotice(diskLow)).toEqual({ runner_id: "r-1", runner: "box" });
  });
});

describe("question and agent message notices", () => {
  it("formats all new question kinds and safely falls back for unknown kinds", () => {
    setLocale("en");
    expect(notificationText(makeNotice("question.answered"))).toBe("answered a question");
    expect(
      notificationText({
        ...makeNotice("question.answered"),
        event: { ...makeNotice("question.answered").event, field: "report_sender" },
      }),
    ).toBe("Report sender answered your question");
    expect(notificationText(makeNotice("question.corrected"))).toBe("corrected an answer");
    expect(notificationText(makeNotice("question.plan_decided"))).toBe("decided on a plan");
    expect(notificationText(makeNotice("question.asked_back"))).toBe("asked back on a question");
    expect(notificationText(makeNotice("question.closed"))).toBe("closed a question");
    expect(notificationText(makeNotice("agent.messaged"))).toBe("sent a message to an agent");
    expect(notificationText(makeNotice("agent.message_undelivered"))).toBe(
      "could not deliver a message to an agent",
    );
    expect(notificationText(makeNotice("agent.unpushed_after_merge"))).toBe(
      "commits left after merge",
    );
    const refusalNotice = (field: string) => {
      const n = makeNotice("issue.merge_refused");
      n.event.field = field;
      return n;
    };
    expect(notificationText(refusalNotice("merge"))).toBe("did not merge automatically");
    expect(notificationText(refusalNotice("move"))).toBe("could not move the issue after merging");
    expect(notificationText(refusalNotice(""))).toBe("did not merge automatically");
    expect(notificationText(makeNotice("future.unknown_kind"))).toBe("made a change");
    expect(notificationText(makeNotice("toString"))).toBe("made a change");
    expect(notificationTitle(makeNotice("question.answered", undefined, ""))).toBe("Question");

    setLocale("tr");
    expect(notificationText(makeNotice("question.answered"))).toBe("bir soruyu yanıtladı");
    expect(
      notificationText({
        ...makeNotice("question.answered"),
        event: { ...makeNotice("question.answered").event, field: "report_sender" },
      }),
    ).toBe("Bildiren sorunu yanıtladı");
    expect(notificationText(makeNotice("question.corrected"))).toBe("bir yanıtı düzeltti");
    expect(notificationText(makeNotice("question.plan_decided"))).toBe("bir planı karara bağladı");
    expect(notificationText(makeNotice("question.asked_back"))).toBe("soruyla ilgili geri sordu");
    expect(notificationText(makeNotice("question.closed"))).toBe("bir soruyu kapattı");
    expect(notificationText(makeNotice("agent.messaged"))).toBe("bir agent'a mesaj gönderdi");
    expect(notificationText(makeNotice("agent.message_undelivered"))).toBe(
      "bir agent'a mesaj iletilemedi",
    );
    expect(notificationText(makeNotice("agent.unpushed_after_merge"))).toBe(
      "birleştirme sonrası commit kaldı",
    );
    expect(notificationText(refusalNotice("merge"))).toBe("otomatik merge etmedi");
    expect(notificationText(refusalNotice("move"))).toBe("merge sonrasında issue'yu taşıyamadı");
    expect(notificationText(refusalNotice(""))).toBe("otomatik merge etmedi");
    expect(notificationText(makeNotice("future.unknown_kind"))).toBe("değişiklik yaptı");
    expect(notificationTitle(makeNotice("question.closed", undefined, ""))).toBe("Soru");
  });

  it("formats grouped project-level and legacy issue-level agent.quiet notices", () => {
    const projectQuiet = (count: string) => {
      const n = makeNotice("agent.quiet", undefined, "Kura");
      n.event.project_id = "p-1";
      n.event.old_value = count;
      n.event.new_value = "bot-1";
      return n;
    };
    const issueQuiet = makeNotice("agent.quiet", undefined, "Work");
    issueQuiet.event.issue_id = "i-1";
    issueQuiet.event.new_value = "bot-1";

    setLocale("en");
    expect(notificationText(projectQuiet("1"))).toBe("1 quiet issue");
    expect(notificationText(projectQuiet("3"))).toBe("3 quiet issues");
    expect(notificationText(issueQuiet)).toBe("its agent has gone quiet");

    setLocale("tr");
    expect(notificationText(projectQuiet("1"))).toBe("1 sessiz issue");
    expect(notificationText(projectQuiet("3"))).toBe("3 sessiz issue");
    expect(notificationText(issueQuiet)).toBe("agent'ından ses çıkmıyor");
  });
});

describe("report notices", () => {
  it("formats all five report notice titles and details in English and Turkish", () => {
    const takenUpDetails = {
      code: "R-1",
      title: "Slow search",
      state: "in_progress" as const,
    };
    const questionDetails = {
      code: "R-2",
      title: "Filter resets on reload",
      state: "in_progress" as const,
      question: "Which filter was selected?",
    };
    const declinedDetails = {
      code: "R-3",
      title: "Sync with another app",
      state: "declined" as const,
      decline_kind: "declined" as const,
      reason: "Belongs elsewhere.",
    };
    const reopenedDetails = {
      code: "R-3",
      title: "Sync with another app",
      state: "received" as const,
    };
    const releasedDetails = {
      code: "R-4",
      title: "Add CSV export",
      state: "released" as const,
      version: "2.5.8",
    };

    setLocale("en");
    expect(notificationTitle(makeNotice("report.taken_up", takenUpDetails))).toBe(
      "Your report was taken up",
    );
    expect(noticeText(takenUpDetails, "report.taken_up")).toBe("R-1 · Slow search");

    expect(notificationTitle(makeNotice("report.question", questionDetails))).toBe(
      "There is a question about your report",
    );
    expect(noticeText(questionDetails, "report.question")).toBe("R-2 · Filter resets on reload");

    expect(notificationTitle(makeNotice("report.declined", declinedDetails))).toBe(
      "Your report was declined",
    );
    expect(noticeText(declinedDetails, "report.declined")).toBe(
      "R-3 · Sync with another app · Reason: Belongs elsewhere.",
    );

    expect(notificationTitle(makeNotice("report.reopened", reopenedDetails))).toBe(
      "Your report is being looked at again",
    );
    expect(noticeText(reopenedDetails, "report.reopened")).toBe("R-3 · Sync with another app");

    expect(notificationTitle(makeNotice("report.released", releasedDetails))).toBe(
      "Your report was released",
    );
    expect(noticeText(releasedDetails, "report.released")).toBe(
      "R-4 · Add CSV export · Released in 2.5.8",
    );
    // Does not fall through to the version notice text even if kind is omitted.
    expect(noticeText(releasedDetails)).toBe("R-4 · Add CSV export · Released in 2.5.8");

    setLocale("tr");
    expect(notificationTitle(makeNotice("report.taken_up", takenUpDetails))).toBe(
      "Raporun ele alındı",
    );
    expect(noticeText(takenUpDetails, "report.taken_up")).toBe("R-1 · Slow search");

    expect(notificationTitle(makeNotice("report.question", questionDetails))).toBe(
      "Raporunla ilgili bir soru var",
    );
    expect(noticeText(questionDetails, "report.question")).toBe("R-2 · Filter resets on reload");

    expect(notificationTitle(makeNotice("report.declined", declinedDetails))).toBe(
      "Raporun reddedildi",
    );
    expect(noticeText(declinedDetails, "report.declined")).toBe(
      "R-3 · Sync with another app · Neden: Belongs elsewhere.",
    );

    expect(notificationTitle(makeNotice("report.reopened", reopenedDetails))).toBe(
      "Raporuna yeniden bakılıyor",
    );
    expect(noticeText(reopenedDetails, "report.reopened")).toBe("R-3 · Sync with another app");

    expect(notificationTitle(makeNotice("report.released", releasedDetails))).toBe(
      "Raporun yayımlandı",
    );
    expect(noticeText(releasedDetails, "report.released")).toBe(
      "R-4 · Add CSV export · 2.5.8 sürümünde çıktı",
    );

    const weirdDetails = {
      name: "should-not-match",
      workspace_id: "ws-1",
      workspace: "Acme",
    };
    const weirdReport = makeNotice("report.question", weirdDetails);
    expect(gitNotice(weirdReport)).toBeUndefined();
    expect(runnerNotice(weirdReport)).toBeUndefined();
    expect(noticeText(weirdDetails, "report.question")).toBe("");
  });
});
