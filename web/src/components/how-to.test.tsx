import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { getLocale, setLocale, t } from "@/i18n";
import { instance, makeAccount, makeProject, makeWorkspace } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";
import { howToTopics } from "./how-to";

function mockWide(matches: boolean) {
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: query === "(min-width: 1024px)" ? matches : false,
    media: query,
    addEventListener: () => {},
    removeEventListener: () => {},
  }));
}

function setupRunners() {
  mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount(),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace({ role: "owner" })],
    "GET /workspaces/workspace-1/projects": [makeProject()],
    "GET /projects/project-1": makeProject(),
    "GET /runners": [],
    "GET /me/api-keys": [],
  });
}

afterEach(() => {
  setLocale("en");
});

describe("HowTo", () => {
  it("starts closed, opens and closes with keyboard on desktop aside, and returns focus", async () => {
    mockWide(true);
    setupRunners();
    const user = userEvent.setup();
    renderApp("/settings/runners");

    const trigger = await screen.findByRole("button", { name: "How it works" });
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("complementary", { name: "How runners work" })).toBeNull();

    trigger.focus();
    await user.keyboard("{Enter}");

    const aside = await screen.findByRole("complementary", { name: "How runners work" });
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    expect(aside).toHaveFocus();
    const pre = aside.querySelector("pre");
    expect(pre).not.toBeNull();
    expect(pre?.className).toContain("whitespace-pre");
    expect(pre?.className).toContain("overflow-x-auto");

    await user.keyboard("{Escape}");
    await waitFor(() =>
      expect(screen.queryByRole("complementary", { name: "How runners work" })).toBeNull(),
    );
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    expect(trigger).toHaveFocus();

    await user.keyboard(" ");
    const reopened = await screen.findByRole("complementary", { name: "How runners work" });
    await user.click(within(reopened).getByRole("button", { name: "Close" }));
    await waitFor(() =>
      expect(screen.queryByRole("complementary", { name: "How runners work" })).toBeNull(),
    );
    expect(trigger).toHaveFocus();
  });

  it("does not close the desktop aside when Escape originates inside a dialog", async () => {
    mockWide(true);
    setupRunners();
    const user = userEvent.setup();
    renderApp("/settings/runners");

    const trigger = await screen.findByRole("button", { name: "How it works" });
    await user.click(trigger);
    await screen.findByRole("complementary", { name: "How runners work" });

    const fakeDialog = document.createElement("div");
    fakeDialog.setAttribute("role", "dialog");
    document.body.appendChild(fakeDialog);
    try {
      fireEvent.keyDown(fakeDialog, { key: "Escape" });
      expect(screen.getByRole("complementary", { name: "How runners work" })).toBeInTheDocument();
    } finally {
      fakeDialog.remove();
    }
  });

  it("opens as a sheet on phone, closes with Escape, and returns focus", async () => {
    mockWide(false);
    setupRunners();
    const user = userEvent.setup();
    renderApp("/settings/runners");

    const trigger = await screen.findByRole("button", { name: "How it works" });
    trigger.focus();
    await user.keyboard("{Enter}");

    const dialog = await screen.findByRole("dialog", { name: "How runners work" });
    expect(dialog).toBeInTheDocument();
    expect(trigger).toHaveAttribute("aria-expanded", "true");

    await user.keyboard("{Escape}");
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "How runners work" })).toBeNull(),
    );
    expect(trigger).toHaveFocus();
  });

  it("closes when navigating to another screen", async () => {
    mockWide(true);
    setupRunners();
    const user = userEvent.setup();
    renderApp("/settings/runners");

    await user.click(await screen.findByRole("button", { name: "How it works" }));
    expect(screen.getByRole("complementary", { name: "How runners work" })).toBeInTheDocument();

    await user.click(screen.getByRole("link", { name: "API keys" }));
    await screen.findByRole("heading", { name: "API keys" });
    expect(screen.queryByRole("complementary")).toBeNull();
    expect(screen.getByRole("button", { name: "How it works" })).toHaveAttribute(
      "aria-expanded",
      "false",
    );
  });

  it("has complete, calm English and Turkish copy for every topic", () => {
    for (const locale of ["en", "tr"] as const) {
      setLocale(locale);
      expect(getLocale()).toBe(locale);
      for (const topic of howToTopics) {
        const fields = [
          t(`howTo.${topic}.title`),
          t(`howTo.${topic}.summary`),
          t(`howTo.${topic}.step1`),
          t(`howTo.${topic}.step2`),
          t(`howTo.${topic}.step3`),
          t(`howTo.${topic}.example`),
          t(`howTo.${topic}.next`),
        ];
        for (const text of fields) {
          expect(text.trim().length, `${locale}:${topic}`).toBeGreaterThan(0);
          expect(text, `${locale}:${topic} key fallback`).not.toMatch(/^howTo\./);
          expect(text, `${locale}:${topic} exclamation`).not.toContain("!");
          expect(text.toLowerCase(), `${locale}:${topic} filler`).not.toMatch(
            /successfully|başarıyla/,
          );
        }
      }
      expect(t("howTo.docsServers.title").toLowerCase()).not.toContain("mcp");
      expect(t("howTo.apiKeys.summary").toLowerCase()).toMatch(/script|ci/);
    }
  });
});
