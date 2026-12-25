import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { setLocale } from "@/i18n";
import { instance, makeAccount, makeProject, makeWorkspace } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";

const repoUrl = "https://github.com/emresimseeek/kura";

function setupSidebar(account = makeAccount()) {
  let current = account;
  const calls = mockApi({
    "GET /instance": instance,
    "GET /me": () => current,
    "PATCH /me": ({ body }: { body: Record<string, unknown> }) => {
      current = { ...current, ...body };
      return current;
    },
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace()],
    "GET /workspaces/workspace-1/projects": [makeProject()],
  });
  return calls;
}

describe("Star on GitHub sidebar link", () => {
  afterEach(() => {
    setLocale("en");
  });

  it("shows a plain external link below Trash and hides it via PATCH /me", async () => {
    const calls = setupSidebar();
    renderApp("/w/acme/inbox");

    const trash = await screen.findByRole("link", { name: "Trash" });
    const link = await screen.findByRole("link", { name: "Star on GitHub" });
    expect(link).toHaveAttribute("href", repoUrl);
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
    expect(trash.compareDocumentPosition(link) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    await userEvent.click(screen.getByRole("button", { name: "Hide Star on GitHub link" }));
    expect(screen.queryByRole("link", { name: "Star on GitHub" })).toBeNull();
    expect(screen.getByRole("link", { name: "Trash" })).toBeInTheDocument();
    expect(calls).toContainEqual(
      expect.objectContaining({ method: "PATCH", body: { show_github_star: false } }),
    );
  });

  it("stays hidden when disabled on the account and can be turned back on in Preferences", async () => {
    const calls = setupSidebar(makeAccount({ show_github_star: false }));
    renderApp("/settings/preferences");

    const toggle = await screen.findByRole("switch", { name: /Show Star on GitHub link/ });
    expect(toggle).not.toBeChecked();

    await userEvent.click(toggle);
    expect(toggle).toBeChecked();
    expect(calls).toContainEqual(
      expect.objectContaining({ method: "PATCH", body: { show_github_star: true } }),
    );
  });

  it("hides the row on initial load when show_github_star is false", async () => {
    setupSidebar(makeAccount({ show_github_star: false }));
    renderApp("/w/acme/inbox");

    await screen.findByRole("link", { name: "Trash" });
    expect(screen.queryByRole("link", { name: "Star on GitHub" })).toBeNull();
  });

  it("renders Turkish labels when the account locale is tr", async () => {
    setupSidebar(makeAccount({ locale: "tr" }));
    renderApp("/w/acme/inbox");

    expect(await screen.findByRole("link", { name: "GitHub'da yıldızla" })).toHaveAttribute(
      "href",
      repoUrl,
    );
    expect(
      screen.getByRole("button", { name: "GitHub'da yıldızla bağlantısını gizle" }),
    ).toBeInTheDocument();
  });
});
