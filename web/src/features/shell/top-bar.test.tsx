import { screen } from "@testing-library/react";
import { instance, makeAccount, makeProject, makeWorkspace } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";

describe("the top bar", () => {
  it("has no buttons to use until the screen is there", async () => {
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount(),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /projects/project-1": () => new Promise(() => {}),
    });
    renderApp("/settings/w/acme/p/WEB/releases");
    // The frame is there, only the screen in it still waits.
    await screen.findByRole("navigation", { name: "Settings menu" });
    const drawn = await screen.findByText("Open releases", { selector: "header button" });
    expect(drawn.closest("[inert]")).not.toBeNull();
    expect(screen.queryByRole("button", { name: "Open releases" })).toBeNull();
  });
});
