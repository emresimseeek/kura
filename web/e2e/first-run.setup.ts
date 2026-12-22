import { execFileSync } from "node:child_process";
import { join, resolve } from "node:path";
import { admin, origin, password, session, slug, workspaceName } from "./env";
import { expect, test as setup } from "./test";

// The first visit creates the administrator. The seeder then fills that workspace.
setup("set up and seed", async ({ page }) => {
  setup.setTimeout(120_000);
  await page.goto("/");
  await expect(page).toHaveURL("/setup");
  await page.getByLabel("Name", { exact: true }).fill(admin.name);
  await page.getByLabel("Email").fill(admin.email);
  await page.getByLabel("Password").fill(password);
  await page.getByLabel("Workspace name").fill(workspaceName);
  await page.getByRole("button", { name: "Create account" }).click();
  await expect(page).toHaveURL(`/w/${slug}`);
  await page.context().storageState({ path: session });

  // KURA_E2E_SEEDER names a finished build of test/seed, for where there is no Go.
  const seeder = process.env.KURA_E2E_SEEDER;
  const [command, args] = seeder ? [resolve(seeder), []] : ["go", ["run", "./test/seed"]];
  execFileSync(command, [...args, "-url", origin], {
    cwd: join(import.meta.dirname, "..", ".."),
    env: { ...process.env, KURA_SEED_PASSWORD: password },
    stdio: ["ignore", "ignore", "inherit"],
  });
});
