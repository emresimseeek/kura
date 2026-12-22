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
  // The keys of an agent stand beside the own ones.
  await page.goto(`/settings/api-keys?of=${agent.id}`);
  const dialog = page.getByRole("dialog");
  const create = async (key: string, chosen?: string) => {
    await page.getByRole("banner").getByRole("button", { name: "Create API key" }).click();
    await expect(dialog.getByRole("combobox", { name: "For" })).toContainText(name);
    await expect(dialog.getByRole("radio", { name: "All projects" })).toBeChecked();
    await dialog.getByLabel("Name").fill(key);
    if (chosen) {
      await dialog.getByRole("radio", { name: "Only chosen projects" }).click();
      await expect(dialog.getByRole("button", { name: "Create API key" })).toBeDisabled();
      await dialog.getByRole("checkbox", { name: chosen }).click();
    }
    await dialog.getByRole("button", { name: "Create API key" }).click();
    const secret = dialog.getByRole("textbox", { name: "Your new key" });
    await expect(secret).toHaveValue(/^kura_/);
    return secret.inputValue();
  };
  const token = await create("Everything");
  await expect(dialog.getByText(`Bearer ${token}`).first()).toBeVisible();
  await expect(dialog.getByText("Waiting for the first call").last()).toBeVisible();
  // The secret is shown once, so a click beside the dialog does not close it.
  await page.mouse.click(5, 5);
  await expect(dialog).toBeVisible();
  const answer = await fetch(new URL("/api/v1/me", page.url()), {
    headers: { authorization: `Bearer ${token}`, "user-agent": "shed/1.0" },
  });
  expect(answer.status).toBe(200);
  await expect(dialog.getByText(/^Connected, /)).toBeVisible({ timeout: 10_000 });
  await expect(dialog.getByText(/shed 1\.0/)).toBeVisible();
  await dialog.getByRole("button", { name: "Done" }).click();
  await create("One project", `${project.name} (${project.key})`);
  await dialog.getByRole("button", { name: "Done" }).click();

  const row = (key: string) => page.getByRole("row").filter({ hasText: key });
  await expect(row("Everything")).toContainText("All projects");
  await expect(row("Everything")).toContainText("Checked the connection");
  await expect(row("One project")).toContainText(project.name);
  await expect(row("One project")).toContainText("Not used yet");
  const saved = await api.get<{ name: string; limited: boolean; project_ids: string[] }[]>(
    `/me/api-keys?user_id=${agent.id}`,
  );
  expect(saved.find((key) => key.name === "Everything")).toMatchObject({ limited: false });
  expect(saved.find((key) => key.name === "One project")).toMatchObject({
    limited: true,
    project_ids: [project.id],
  });

  await page.getByRole("link", { name: "Everything" }).click();
  const record = page.getByRole("table", { name: "Record" });
  await expect(record.getByRole("row").nth(1)).toContainText("Checked the connection");
  await page.getByRole("radio", { name: "Errors" }).click();
  await expect(page.getByText("No errors in the last 30 days")).toBeVisible();
});
