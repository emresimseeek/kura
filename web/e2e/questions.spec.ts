import { origin, slug } from "./env";
import { expect, test } from "./test";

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
