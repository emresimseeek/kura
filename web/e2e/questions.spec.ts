import { origin, password, slug } from "./env";
import { Api, expect, signedOut, test } from "./test";

test("answers a standalone question without an issue in Needs you", async ({ page, api }) => {
  const project = await api.createProject();
  const workspaceId = await api.workspaceId();
  const me = await api.get<{ id: string }>("/me");
  const { user: agent } = await api.post<{ user: { id: string } }>(
    `/workspaces/${workspaceId}/agents`,
    { name: `Asker ${project.key}` },
  );
  const { token } = await api.post<{ token: string }>("/me/api-keys", {
    name: `Ask key ${project.key}`,
    user_id: agent.id,
    project_ids: [project.id],
    scopes: ["read", "write"],
  });

  const ask = await page.request.fetch(`${origin}/api/v1/projects/${project.id}/questions`, {
    method: "POST",
    headers: { Authorization: `Bearer ${token}` },
    data: {
      body: `Which storage tier for ${project.key}?`,
      explanation: "Needed before provisioning.",
      options: ["Standard", "Archive"],
      to_user_id: me.id,
    },
  });
  expect(ask.ok()).toBe(true);
  const created = (await ask.json()) as { id: string };

  await page.goto(`/w/${slug}/needs-you`);
  await expect(page.getByText(`Which storage tier for ${project.key}?`)).toBeVisible();
  await page.getByRole("button", { name: "Standard" }).click();
  await expect(page.getByText(`Which storage tier for ${project.key}?`)).toBeHidden();

  const after = await api.get<{ state: string; answer: string | null }>(`/questions/${created.id}`);
  expect(after.state).toBe("answered");
  expect(after.answer).toBe("Standard");
});

test("answers a wait_for all question from two receivers and settles when both answer", async ({
  page,
  api,
  browser,
}) => {
  const project = await api.createProject();
  const workspaceId = await api.workspaceId();
  const me = await api.get<{ id: string; name: string }>("/me");

  const stamp = `${project.key.toLowerCase()}.${Date.now()}`;
  const email = `second.${stamp}@example.com`;
  const { url } = await api.post<{ url: string }>(`/workspaces/${workspaceId}/invitations`, {
    email,
    role: "member",
  });
  const secondContext = await browser.newContext({ baseURL: origin, storageState: signedOut });
  try {
    const secondApi = new Api(secondContext.request);
    await secondApi.post("/auth/register", {
      name: `Second ${project.key}`,
      email,
      password,
      invite: url.split("/").at(-1),
    });
    const second = await secondApi.get<{ id: string; name: string }>("/me");
    const secondPage = await secondContext.newPage();

    const { user: agent } = await api.post<{ user: { id: string } }>(
      `/workspaces/${workspaceId}/agents`,
      { name: `AllAsker ${project.key}` },
    );
    const { token } = await api.post<{ token: string }>("/me/api-keys", {
      name: `All key ${project.key}`,
      user_id: agent.id,
      project_ids: [project.id],
      scopes: ["read", "write"],
    });

    const body = `Approve release window for ${project.key}?`;
    const ask = await page.request.fetch(`${origin}/api/v1/projects/${project.id}/questions`, {
      method: "POST",
      headers: { Authorization: `Bearer ${token}` },
      data: {
        body,
        options: ["Agree A", "Agree B"],
        to_user_ids: [me.id, second.id],
        wait_for: "all",
      },
    });
    expect(ask.ok()).toBe(true);
    const created = (await ask.json()) as { id: string };

    // First receiver answers from Needs you; question stays open for the second receiver.
    await page.goto(`/w/${slug}/needs-you`);
    const firstRow = page.locator(`[data-need-question-id="${created.id}"]`);
    await expect(firstRow.getByText(body)).toBeVisible();
    await expect(
      firstRow.getByText("Waiting for everyone · 0 of 2 answered · Waits for you"),
    ).toBeVisible();
    await expect(firstRow.getByRole("list", { name: "Receivers" })).toBeVisible();
    await firstRow.getByRole("button", { name: "Agree A" }).click();
    await expect(firstRow).toBeHidden();

    const mid = await api.get<{
      state: string;
      answer: string | null;
      receivers: { user_id: string | null; answer: string | null }[];
    }>(`/questions/${created.id}`);
    expect(mid.state).toBe("open");
    expect(mid.answer).toBeNull();
    expect(mid.receivers.find((r) => r.user_id === me.id)?.answer).toBe("Agree A");

    // Second receiver sees the first receiver's answer in Needs you and finishes the question.
    await secondPage.goto(`/w/${slug}/needs-you`);
    const secondRow = secondPage.locator(`[data-need-question-id="${created.id}"]`);
    await expect(secondRow.getByText(body)).toBeVisible();
    await expect(
      secondRow.getByText("Waiting for everyone · 1 of 2 answered · Waits for you"),
    ).toBeVisible();
    await expect(
      secondRow.getByRole("list", { name: "Receivers" }).getByText("Agree A"),
    ).toBeVisible();
    await secondRow.getByRole("button", { name: "Agree B" }).click();
    await expect(secondRow).toBeHidden();

    const done = await api.get<{
      state: string;
      answer: string | null;
      receivers: { user_id: string | null; answer: string | null }[];
    }>(`/questions/${created.id}`);
    expect(done.state).toBe("answered");
    expect(done.receivers.find((r) => r.user_id === me.id)?.answer).toBe("Agree A");
    expect(done.receivers.find((r) => r.user_id === second.id)?.answer).toBe("Agree B");

    // First receiver sees both answers in Conversations (Finished).
    await page.goto(`/w/${slug}/conversations?tab=finished&id=${created.id}&project=${project.id}`);
    await expect(page.getByText("Answered by all 2")).toBeVisible();
    const finishedList = page.getByRole("list", { name: "Receivers" });
    await expect(finishedList.getByText("Agree A")).toBeVisible();
    await expect(finishedList.getByText("Agree B")).toBeVisible();
  } finally {
    await secondContext.close();
  }
});
