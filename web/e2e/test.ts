import {
  type APIRequestContext,
  type Browser,
  test as base,
  expect,
  type Page,
} from "@playwright/test";
import { origin, password, slug } from "./env";

export { expect };

/** Waits until nothing on the screen says that it still loads. */
export const loaded = (page: Page) =>
  expect(page.locator("[data-slot=skeleton], [aria-busy=true]")).toHaveCount(0);

type Json = Record<string, unknown>;
export type Project = { id: string; key: string; name: string; space_id: string };

let projects = 0;

/** Calls /api/v1 with the session of the test. Throws when the server refuses. */
export class Api {
  constructor(private request: APIRequestContext) {}

  async send<T>(method: string, path: string, data?: Json): Promise<T> {
    const response = await this.request.fetch(`/api/v1${path}`, { method, data });
    const body = await response.text();
    if (!response.ok()) throw new Error(`${method} ${path}: ${response.status()} ${body}`);
    return (body ? JSON.parse(body) : undefined) as T;
  }
  get<T>(path: string) {
    return this.send<T>("GET", path);
  }
  post<T>(path: string, data: Json = {}) {
    return this.send<T>("POST", path, data);
  }
  patch<T>(path: string, data: Json) {
    return this.send<T>("PATCH", path, data);
  }

  async workspaceId(): Promise<string> {
    const all = await this.get<{ id: string; slug: string }[]>("/workspaces");
    const found = all.find((workspace) => workspace.slug === slug);
    if (!found) throw new Error(`No workspace ${slug}`);
    return found.id;
  }

  /** An own project, so tests that run at the same time do not see each other's changes. */
  async createProject(settings: Json = {}): Promise<Project> {
    // Counted, not random: two tests of one run never get the same key.
    const letters = (n: number, length: number) =>
      Array.from({ length }, (_, i) =>
        String.fromCharCode(65 + (Math.floor(n / 26 ** (length - 1 - i)) % 26)),
      ).join("");
    const key = `T${letters(test.info().workerIndex, 2)}${letters(projects++, 3)}`;
    const project = await this.post<Project>(`/workspaces/${await this.workspaceId()}/projects`, {
      name: `Test ${key}`,
      key,
    });
    if (Object.keys(settings).length > 0) await this.patch(`/projects/${project.id}`, settings);
    return this.get<Project>(`/projects/${project.id}`);
  }

  createIssue(project: Project, title: string, fields: Json = {}) {
    return this.post<{ id: string; key: string }>(`/projects/${project.id}/issues`, {
      title,
      ...fields,
    });
  }
}

/** Signs in through the form. For tests with `test.use({ storageState: signedOut })`. */
export async function signIn(page: Page, email: string) {
  await page.goto("/sign-in");
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page).not.toHaveURL(/sign-in/);
}

/** A window of another person, signed in without the form. Close it with its context. */
export async function signedIn(browser: Browser, email: string, secret = password): Promise<Page> {
  const context = await browser.newContext({ baseURL: origin, storageState: signedOut });
  await new Api(context.request).post("/auth/login", { email, password: secret });
  return context.newPage();
}

export const signedOut = { cookies: [], origins: [] };

/**
 * `api` talks to the server as the signed-in user. Every test fails on a script
 * error, a console error, and an answer of the server with status 500 or more.
 */
export const test = base.extend<{ api: Api; noErrors: undefined }>({
  api: async ({ page }, use) => use(new Api(page.request)),
  noErrors: [
    async ({ page }, use) => {
      const problems: string[] = [];
      page.on("pageerror", (error) => problems.push(error.stack ?? error.message));
      page.on("console", (message) => {
        // The browser reports every 4xx this way. Tests check expected refusals themselves.
        if (message.type() === "error" && !message.text().startsWith("Failed to load resource")) {
          problems.push(message.text());
        }
      });
      page.on("response", (response) => {
        if (response.status() >= 500) problems.push(`${response.status()} ${response.url()}`);
      });
      await use(undefined);
      // The page may still ask for something. A route that answers it must not fail a test that is over.
      await page.unrouteAll({ behavior: "ignoreErrors" });
      expect(problems).toEqual([]);
    },
    { auto: true },
  ],
});
