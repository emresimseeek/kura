import { createHmac } from "node:crypto";
import { createServer, type IncomingHttpHeaders } from "node:http";
import type { AddressInfo } from "node:net";
import { slug } from "./env";
import { expect, test } from "./test";

test("an assigned agent is called through a signed webhook", async ({ page, api }) => {
  const calls: { headers: IncomingHttpHeaders; body: string }[] = [];
  const receiver = createServer((request, response) => {
    let body = "";
    request.on("data", (part) => {
      body += part;
    });
    request.on("end", () => {
      calls.push({ headers: request.headers, body });
      response.end();
    });
  });
  await new Promise<void>((resolve) => receiver.listen(0, "127.0.0.1", resolve));
  const { port } = receiver.address() as AddressInfo;
  const project = await api.createProject();
  const { key } = await api.createIssue(project, "Tidy the shelf");
  const agent = `Agent ${project.key}`;
  await api.post(`/workspaces/${await api.workspaceId()}/agents`, { name: agent });

  try {
    await page.goto(`/w/${slug}`);
    await page.goto("/settings/admin/webhooks");
    await page.getByRole("button", { name: "Create webhook" }).first().click();
    const dialog = page.getByRole("dialog");
    await dialog.getByLabel("Name").fill(`Receiver ${project.key}`);
    await dialog.getByLabel("Address").fill(`http://127.0.0.1:${port}/`);
    await dialog.getByRole("button", { name: "Create webhook" }).click();
    const secret = await dialog.getByRole("textbox", { name: /secret/i }).inputValue();
    await dialog.getByRole("button", { name: "Done" }).click();

    await page.goto(`/w/${slug}/issue/${key}`);
    await page.getByRole("button", { name: /^Assignee:/ }).click();
    await page.getByRole("option", { name: agent }).click();
    await expect(page.getByText(`${agent} was asked to start.`)).toBeVisible();

    const mine = () => calls.find((call) => JSON.parse(call.body).issue_key === key);
    await expect.poll(mine, { timeout: 15_000 }).toBeTruthy();
    const call = mine();
    const signature = createHmac("sha256", secret)
      .update(call?.body ?? "")
      .digest("hex");
    expect(call?.headers["x-kura-signature"]).toBe(`sha256=${signature}`);
    expect(JSON.parse(call?.body ?? "")).toMatchObject({ kind: "agent.assigned" });
  } finally {
    const hooks = await api.get<{ id: string; name: string }[]>("/admin/webhooks");
    for (const hook of hooks.filter((item) => item.name === `Receiver ${project.key}`)) {
      await api.send("DELETE", `/admin/webhooks/${hook.id}`);
    }
    receiver.closeAllConnections();
    receiver.close();
  }
});

test("makes a key of an agent for all projects or for chosen ones", async ({ page, api }) => {
  const project = await api.createProject();
  const name = `Agent ${project.key}`;
  const workspace = await api.workspaceId();
  const { user: agent } = await api.post<{ user: { id: string } }>(
    `/workspaces/${workspace}/agents`,
    { name },
  );
  // People look for the keys of an agent beside their own.
  await page.goto("/settings/api-keys");
  await page.getByRole("button", { name: `API keys of ${name}` }).click();
  const keys = page.getByRole("dialog", { name: `API keys of ${name}` });
  const form = page.getByRole("dialog", { name: "Create API key" });
  const create = async (key: string, chosen?: string) => {
    await keys.getByRole("button", { name: "Create API key" }).click();
    await expect(form.getByRole("radio", { name: "All projects" })).toBeChecked();
    await form.getByLabel("Name").fill(key);
    if (chosen) {
      await form.getByRole("radio", { name: "Only chosen projects" }).click();
      await expect(form.getByRole("button", { name: "Create API key" })).toBeDisabled();
      await form.getByRole("checkbox", { name: chosen }).click();
    }
    await form.getByRole("button", { name: "Create API key" }).click();
    await expect(form.getByRole("textbox", { name: "Your new key" })).toHaveValue(/^kura_/);
    await form.getByRole("button", { name: "Done" }).click();
  };
  await create("Everything");
  await create("One project", `${project.name} (${project.key})`);

  const row = (key: string) => keys.getByRole("listitem").filter({ hasText: key });
  await expect(row("Everything")).toContainText("All projects");
  await expect(row("One project")).toContainText(project.name);
  const saved = await api.get<{ name: string; limited: boolean; project_ids: string[] }[]>(
    `/me/api-keys?user_id=${agent.id}`,
  );
  expect(saved.find((key) => key.name === "Everything")).toMatchObject({ limited: false });
  expect(saved.find((key) => key.name === "One project")).toMatchObject({
    limited: true,
    project_ids: [project.id],
  });
});
