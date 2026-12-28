import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { instance, makeAccount, makeProject, makeWorkspace } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";

vi.mock("./report-dialog", () => {
  throw new TypeError("Failed to fetch dynamically imported module");
});

beforeEach(() => {
  // React logs errors caught by an error boundary.
  vi.spyOn(console, "error").mockImplementation(() => {});
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe("ReportDialog failed load", () => {
  it("shows the failure dialog, closes it cleanly, and shows it again on reopen", async () => {
    mockApi({
      "GET /instance": { ...instance, reports_enabled: true },
      "GET /me": makeAccount(),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
    });
    const actor = userEvent.setup();
    renderApp("/w/acme/inbox");

    const trigger = await screen.findByRole("button", { name: "Report to Kura" });
    await actor.click(trigger);

    const dialog = within(await screen.findByRole("dialog", { name: "Something went wrong" }));
    expect(dialog.getByRole("button", { name: "Try again" })).toBeInTheDocument();

    const [closeButton] = dialog.getAllByRole("button", { name: "Close" });
    if (!closeButton) throw new Error("Missing Close button");
    await actor.click(closeButton);
    expect(screen.queryByRole("dialog")).toBeNull();

    // Closing reset both reportOpen and reportLoaded, so clicking again shows the dialog again.
    await actor.click(trigger);
    expect(await screen.findByRole("dialog", { name: "Something went wrong" })).toBeVisible();
  });
});
