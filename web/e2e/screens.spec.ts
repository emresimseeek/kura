import { slug } from "./env";
import { expect, test } from "./test";

const workspace = `/w/${slug}`;
const project = `${workspace}/p/APP`;
const settings = `/settings/w/${slug}`;
const under = (base: string, names: string) => names.split(" ").map((name) => `${base}/${name}`);

const screens = [
  workspace,
  ...under(workspace, "projects inbox my-issues search?q=order activity trash wiki issue/APP-1"),
  ...under(
    project,
    "board list backlog calendar timeline sprints releases reports wiki board?issue=APP-2",
  ),
  ...under("/settings", "profile preferences notifications security calendar api-keys"),
  ...under(settings, "general members agents labels standards templates transfer"),
  ...under(`${settings}/p/APP`, "general access workflow transitions fields standards sprints"),
  ...under("/settings/admin", "overview users workspaces audit system settings webhooks"),
];

for (const path of screens) {
  test(`opens ${path}`, async ({ page }) => {
    const refused: string[] = [];
    page.on("response", (response) => {
      if (response.status() >= 400) refused.push(`${response.status()} ${response.url()}`);
    });
    await page.goto(path);
    await expect(page.getByRole("heading", { level: 1 }).first()).toHaveText(/\S/);
    await page.waitForLoadState("networkidle");
    expect(refused).toEqual([]);
  });
}
