import { createHmac } from "node:crypto";
import { createServer, type IncomingHttpHeaders } from "node:http";
import type { AddressInfo } from "node:net";
import { slug, workspaceName } from "./env";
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
    await page.goto("/settings/admin/webhooks");
    await page.getByRole("button", { name: "Create webhook" }).first().click();
    const dialog = page.getByRole("dialog");
    await dialog.getByLabel("Name").fill(`Receiver ${project.key}`);
    await dialog.getByLabel("Address").fill(`http://127.0.0.1:${port}/`);
    await dialog.getByRole("combobox", { name: "Workspace" }).click();
    await page.getByRole("option", { name: workspaceName }).click();
    await dialog.getByRole("button", { name: "Create webhook" }).click();
    const secret = await dialog.getByRole("textbox", { name: /secret/i }).inputValue();
    await dialog.getByRole("button", { name: "Done" }).click();

    await page.goto(`/w/${slug}/issue/${key}`);
    await page.getByRole("button", { name: /^Assignee:/ }).click();
    await page.getByRole("option", { name: agent }).click();
    await expect(
      page.getByText(new RegExp(`^This waits for ${agent} · .+ to start\\.$`)),
    ).toBeVisible();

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
    await dialog.getByRole("textbox", { name: "Name" }).fill(key);
    if (chosen) {
      await dialog.getByRole("radio", { name: "Only chosen projects" }).click();
      await expect(dialog.getByRole("button", { name: "Create API key" })).toBeDisabled();
      await dialog.getByRole("checkbox", { name: chosen }).click();
      await dialog.getByRole("checkbox", { name: "Programs work under their own names" }).click();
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
  await dialog.getByRole("button", { name: "Done" }).click();
  await create("One project", `${project.name} (${project.key})`);
  await dialog.getByRole("button", { name: "Done" }).click();

  const row = (key: string) => page.getByRole("listitem").filter({ hasText: key });
  await expect(row("Everything")).toContainText("All projects");
  await expect(row("One project")).toContainText(project.name);
  await expect(row("One project")).toContainText("Not used yet");
  const saved = await api.get<
    { name: string; limited: boolean; project_ids: string[]; own_names: boolean }[]
  >(`/me/api-keys?user_id=${agent.id}`);
  expect(saved.find((key) => key.name === "Everything")).toMatchObject({
    limited: false,
    own_names: true,
  });
  expect(saved.find((key) => key.name === "One project")).toMatchObject({
    limited: true,
    project_ids: [project.id],
    own_names: false,
  });

  await page.getByRole("link", { name: "Everything" }).click();
  await page.getByRole("radio", { name: "Errors" }).click();
  await expect(page.getByText("No errors in the last 30 days")).toBeVisible();
});

test("a handover note stands on the issue, and a person writes the next one", async ({
  page,
  api,
}) => {
  const project = await api.createProject();
  const { id, key } = await api.createIssue(project, "Tidy the shelf");
  await api.patch(`/issues/${id}`, { handover: { done: "The lower shelf" } });
  await page.goto(`/w/${slug}/issue/${key}`);
  await expect(page.getByText("The lower shelf")).toBeVisible();

  await page.getByRole("button", { name: "Write handover note" }).click();
  await page.getByRole("textbox", { name: "Not done", exact: true }).fill("The upper shelf");
  await page.getByRole("button", { name: "Save handover note" }).click();
  await expect(page.getByRole("definition").filter({ hasText: "The upper shelf" })).toBeVisible();
  await expect(page.getByText("The lower shelf")).toHaveCount(0);

  await page.getByRole("button", { name: /earlier/ }).click();
  await expect(page.getByText("The lower shelf")).toBeVisible();
});

test("a person answers the question of an agent, which then goes on", async ({ page, api }) => {
  const project = await api.createProject();
  const { id, key } = await api.createIssue(project, "Paint the shelf");
  const { user: agent } = await api.post<{ user: { id: string; name: string } }>(
    `/workspaces/${await api.workspaceId()}/agents`,
    { name: `Agent ${project.key}` },
  );
  const { token } = await api.post<{ token: string }>("/me/api-keys", {
    name: "Painter",
    user_id: agent.id,
    scopes: ["read", "write"],
  });
  const asAgent = async (path: string, data: object) => {
    const answer = await fetch(new URL(`/api/v1/issues/${id}${path}`, page.url()), {
      method: "POST",
      headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
      body: JSON.stringify(data),
    });
    expect(answer.ok).toBe(true);
  };
  await page.goto(`/w/${slug}/issue/${key}`);
  await expect(page.getByRole("heading", { name: "Paint the shelf" })).toBeVisible();
  await asAgent("/claim", {});
  await asAgent("/questions", { body: "Which color?", options: ["Red", "Blue"] });

  // It comes to the open page by itself.
  const question = page.getByRole("region", {
    name: new RegExp(`^${agent.name} · .+ asks and waits`),
  });
  await expect(question).toContainText("Which color?");
  await question.getByRole("button", { name: "Blue" }).click();
  await expect(question).toHaveCount(0);
  await expect(
    page.getByText(new RegExp(`^${agent.name} · .+ is working on this\\.$`)),
  ).toBeVisible();
  await expect(page.getByRole("list").filter({ hasText: "Which color?" })).toContainText("Blue");

  await asAgent("/questions", { body: "How many coats?", options: ["One", "Two"] });
  await question.getByLabel("Or in your own words").fill("Three thin ones");
  await question.getByRole("button", { name: "Answer" }).click();
  await expect(question).toHaveCount(0);
  await expect(page.getByText("Three thin ones")).toBeVisible();
});

test("a person sends a plan back, approves the next one and stops the agent", async ({
  page,
  api,
}) => {
  const project = await api.createProject();
  const { id, key } = await api.createIssue(project, "Move the shelf");
  const { user: agent } = await api.post<{ user: { id: string; name: string } }>(
    `/workspaces/${await api.workspaceId()}/agents`,
    { name: `Agent ${project.key}` },
  );
  const { token } = await api.post<{ token: string }>("/me/api-keys", {
    name: "Mover",
    user_id: agent.id,
    scopes: ["read", "write"],
  });
  const asAgent = (path: string, data: object) =>
    fetch(new URL(`/api/v1/issues/${id}${path}`, page.url()), {
      method: "POST",
      headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
      body: JSON.stringify(data),
    });
  await page.goto(`/w/${slug}/issue/${key}`);
  await expect(page.getByRole("heading", { name: "Move the shelf" })).toBeVisible();
  expect((await asAgent("/claim", {})).ok).toBe(true);
  expect((await asAgent("/questions", { plan: "To the left wall." })).ok).toBe(true);

  const plan = page.getByRole("region", { name: "Plan waits for your approval" });
  await expect(plan).toContainText("To the left wall.");
  await plan.getByRole("button", { name: "Send back" }).click();
  const field = plan.getByLabel("What should change?");
  await expect(field).toBeFocused();
  await expect(plan.getByRole("button", { name: "Send", exact: true })).toBeDisabled();
  await field.fill("The window is there.");
  await plan.getByRole("button", { name: "Send", exact: true }).click();
  await expect(plan).toHaveCount(0);
  await expect(page.getByRole("button", { name: /^Plan, sent back by/ })).toBeVisible();
  await expect(page.getByText("The window is there.")).toBeVisible();

  expect((await asAgent("/questions", { plan: "To the right wall." })).ok).toBe(true);
  await expect(plan).toContainText("To the right wall.");
  await plan.getByRole("button", { name: "Approve" }).click();
  await expect(plan).toHaveCount(0);
  const decided = page.getByRole("button", { name: /^Plan, approved by/ });
  await expect(page.getByText("To the right wall.")).toHaveCount(0);
  await decided.click();
  await expect(page.getByText("To the right wall.")).toBeVisible();

  await page.getByRole("button", { name: "Stop", exact: true }).click();
  await expect(page.getByText(/^Stopped by .* The agent hears of it/)).toBeVisible();
  expect((await asAgent("/comments", { body: "One more thing" })).status).toBe(409);
  await page.getByRole("tab", { name: /^Runs/ }).click();
  await expect(page.getByRole("tabpanel").getByRole("listitem")).toContainText("Stopped");
});

test("what waits for a person stands under Needs you until it is settled", async ({
  page,
  api,
}) => {
  const project = await api.createProject();
  const title = `Paint the door of ${project.key}`;
  const { id, key } = await api.createIssue(project, title);
  const detail = await api.get<{ statuses: { id: string; name: string }[] }>(
    `/projects/${project.id}`,
  );
  const status = (name: string) => detail.statuses.find((item) => item.name === name)?.id;
  await page.goto(`/w/${slug}/needs-you`);
  await expect(page.getByRole("heading", { name: "Needs you" })).toBeVisible();

  // It comes and goes by itself on the open screen.
  await api.patch(`/statuses/${status("In Review")}`, { waits_for_person: true });
  await api.patch(`/issues/${id}`, { status_id: status("In Review") });
  const row = page.getByRole("main").getByRole("listitem").filter({ hasText: title });
  await expect(row).toContainText("In Review");
  await expect(
    page.getByRole("link", { name: /^Needs you \d+ issues? waits? for you/ }),
  ).toBeVisible();
  await row.getByRole("button", { name: "Open" }).click();
  await expect(page.getByRole("complementary", { name: new RegExp(key) })).toBeVisible();
  await expect(row).toBeVisible();
  await api.patch(`/issues/${id}`, { status_id: status("Done") });
  await expect(row).toHaveCount(0);
});
