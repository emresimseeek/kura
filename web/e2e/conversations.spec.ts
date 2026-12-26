import { origin, slug } from "./env";
import { expect, test } from "./test";

test("opens Conversations, answers a question, and moves to the next waiting one", async ({
  page,
  api,
}) => {
  const project = await api.createProject();
  const workspaceId = await api.workspaceId();
  const me = await api.get<{ id: string }>("/me");
  const { user: agent } = await api.post<{ user: { id: string } }>(
    `/workspaces/${workspaceId}/agents`,
    { name: `ConvAgent ${project.key}` },
  );
  const { token } = await api.post<{ token: string }>("/me/api-keys", {
    name: `Conv key ${project.key}`,
    user_id: agent.id,
    project_ids: [project.id],
    scopes: ["read", "write"],
  });

  const ask = async (body: string) => {
    const res = await page.request.fetch(`${origin}/api/v1/projects/${project.id}/questions`, {
      method: "POST",
      headers: { Authorization: `Bearer ${token}` },
      data: {
        body,
        explanation: "Decision needed.",
        options: ["First option", "Second option"],
        to_user_id: me.id,
      },
    });
    expect(res.ok()).toBe(true);
    return (await res.json()) as { id: string };
  };

  const firstText = `First choice for ${project.key}?`;
  const secondText = `Second choice for ${project.key}?`;
  const first = await ask(firstText);
  const second = await ask(secondText);

  // Other tests ask the same person at the same time.
  await page.goto(`/w/${slug}/conversations?id=${first.id}&project=${project.id}`);
  await expect(page.getByText(firstText).first()).toBeVisible();
  // The answer comes back only after the live update has taken the form away.
  const option = page.getByRole("button", { name: /First option/ });
  await page.route(`**/api/v1/questions/${first.id}/answer`, async (route) => {
    const response = await route.fetch();
    await expect(option).toHaveCount(0);
    await route.fulfill({ response });
  });
  await option.click();

  await expect(page).toHaveURL(new RegExp(`id=${second.id}`));
  await expect(page.getByText(secondText).first()).toBeVisible();
});
