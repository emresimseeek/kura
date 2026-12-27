import { afterEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { questionDeliveryText } from "./conversation-detail";

describe("questionDeliveryText", () => {
  const now = Date.UTC(2026, 11, 27, 12, 0, 0);

  afterEach(() => {
    setLocale("en");
  });

  it("formats hook-supported no_hook with active time and setup step", () => {
    expect(
      questionDeliveryText(
        {
          state: "no_session",
          reason: "no_hook",
          program: "Claude Code",
          last_used_at: now - 3 * 60_000,
          hook_supported: true,
        },
        now,
      ),
    ).toBe(
      "Claude Code was active 3 minutes ago but has no wake hook. It sees this at its next call. Its owner sets the hook up on Connect a program.",
    );
  });

  it("uses just now inside the first minute", () => {
    expect(
      questionDeliveryText(
        {
          state: "no_session",
          reason: "no_hook",
          program: "Claude Code",
          last_used_at: now - 15_000,
          hook_supported: true,
        },
        now,
      ),
    ).toBe(
      "Claude Code was active just now but has no wake hook. It sees this at its next call. Its owner sets the hook up on Connect a program.",
    );
  });

  it("does not advise setting up a hook for programs without one", () => {
    const text = questionDeliveryText(
      {
        state: "no_session",
        reason: "no_hook",
        program: "Antigravity",
        last_used_at: now - 3 * 60_000,
      },
      now,
    );
    expect(text).toBe(
      "Antigravity was active 3 minutes ago and has no wake hook. It sees this at its next call.",
    );
    expect(text).not.toContain("Connect a program");
  });

  it("handles asleep, no_connection, unused, unnamed, and unopened states", () => {
    expect(
      questionDeliveryText(
        {
          state: "no_session",
          reason: "asleep",
          program: "Codex",
          last_used_at: now - 2 * 60 * 60_000,
        },
        now,
      ),
    ).toBe(
      "Codex was active 2 hours ago and has a wake hook, but no session is open. It sees this at its next call, or when a session with the hook opens.",
    );
    expect(
      questionDeliveryText(
        { state: "no_session", reason: "no_hook", program: "Codex", hook_supported: true },
        now,
      ),
    ).toBe(
      "Codex has no wake hook. It sees this at its next call. Its owner sets the hook up on Connect a program.",
    );
    expect(questionDeliveryText({ state: "no_session", reason: "no_hook" }, now)).toBe(
      "The receiver's connection has no wake hook. It sees this at its next call.",
    );
    expect(questionDeliveryText({ state: "no_session", reason: "asleep" }, now)).toBe(
      "The receiver has a wake hook, but no session is open. It sees this at its next call, or when a session with the hook opens.",
    );
    expect(questionDeliveryText({ state: "no_session", reason: "no_connection" }, now)).toBe(
      "The receiver has no connection that can reach this project. They see this in Kura, or can connect a program for this project.",
    );
    expect(questionDeliveryText({ state: "unopened", tries: 1 }, now)).toBe(
      "Not opened after 1 try. It stays in the inbox.",
    );
    expect(questionDeliveryText({ state: "unopened", tries: 3 }, now)).toBe(
      "Not opened after 3 tries. It stays in the inbox.",
    );
  });

  it("translates delivery reasons into Turkish", () => {
    setLocale("tr");
    expect(
      questionDeliveryText(
        {
          state: "no_session",
          reason: "no_hook",
          program: "Claude Code",
          last_used_at: now - 3 * 60_000,
          hook_supported: true,
        },
        now,
      ),
    ).toBe(
      "Claude Code 3 dakika önce etkindi ama wake hook'u yok. Bunu bir sonraki çağrısında görür. Sahibi hook'u Program bağla sayfasında kurar.",
    );
    const anti = questionDeliveryText(
      {
        state: "no_session",
        reason: "no_hook",
        program: "Antigravity",
        last_used_at: now - 3 * 60_000,
      },
      now,
    );
    expect(anti).toBe(
      "Antigravity 3 dakika önce etkindi ve wake hook'u yok. Bunu bir sonraki çağrısında görür.",
    );
    expect(anti).not.toContain("Program bağla");
  });
});
