import { spawn } from "node:child_process";
import { once } from "node:events";
import { existsSync, mkdtempSync, rmSync } from "node:fs";
import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { admin, onPostgres, password, slug, workspaceName } from "./env";
import { test as base, expect, signedOut } from "./test";

interface FakeJiraHandle {
  url: string;
  hostPort: string;
  token: string;
  email: string;
  blockNextProjectRead: () => { entered: Promise<void>; release: () => void };
  close: () => Promise<void>;
}

async function startFakeJira(): Promise<FakeJiraHandle> {
  const email = "mira@example.com";
  const token = "fake-jira-token-123";
  const expectedAuth = `Basic ${Buffer.from(`${email}:${token}`).toString("base64")}`;

  const project = {
    id: "10001",
    key: "OPS",
    name: "Operations",
    description: "Operational tasks",
    projectTypeKey: "software",
    archived: false,
  };
  const taskType = { id: "10002", name: "Task", subtask: false, hierarchyLevel: 0 };
  const statusTodo = {
    id: "1",
    name: "To Do",
    statusCategory: { id: 2, key: "new", name: "To Do" },
  };
  const statusDone = {
    id: "2",
    name: "Done",
    statusCategory: { id: 3, key: "done", name: "Done" },
  };
  const priorityMajor = { id: "3", name: "Major" };
  const userMira = {
    accountId: "acc-1",
    displayName: "Mira Stone",
    emailAddress: "mira@example.com",
    active: true,
  };
  const userDeniz = {
    accountId: "acc-2",
    displayName: "Deniz Kaya",
    emailAddress: "deniz@example.com",
    active: true,
  };
  const issues = [
    {
      id: "20001",
      key: "OPS-1",
      fields: {
        summary: "Set up monitoring alerts",
        description: {
          type: "doc",
          version: 1,
          content: [
            {
              type: "paragraph",
              content: [{ type: "text", text: "Configure paging thresholds." }],
            },
          ],
        },
        issuetype: taskType,
        status: statusTodo,
        priority: priorityMajor,
        labels: ["ops"],
        reporter: userMira,
        assignee: userDeniz,
        created: "2026-12-01T10:00:00.000+0000",
        updated: "2026-12-02T12:00:00.000+0000",
        comment: {
          total: 1,
          comments: [
            {
              id: "30001",
              author: userDeniz,
              body: {
                type: "doc",
                version: 1,
                content: [
                  { type: "paragraph", content: [{ type: "text", text: "Drafted rules." }] },
                ],
              },
              created: "2026-12-02T11:00:00.000+0000",
              updated: "2026-12-02T11:00:00.000+0000",
            },
          ],
        },
        worklog: { total: 0, worklogs: [] },
        issuelinks: [],
        attachment: [],
        watches: { watchCount: 2 },
        votes: { votes: 1 },
      },
    },
    {
      id: "20002",
      key: "OPS-2",
      fields: {
        summary: "Rotate staging certificates",
        issuetype: taskType,
        status: statusDone,
        priority: priorityMajor,
        labels: [],
        reporter: userMira,
        created: "2026-12-03T10:00:00.000+0000",
        updated: "2026-12-04T12:00:00.000+0000",
        resolutiondate: "2026-12-04T12:00:00.000+0000",
        comment: { total: 0, comments: [] },
        worklog: { total: 0, worklogs: [] },
        issuelinks: [],
        attachment: [],
        watches: { watchCount: 0 },
        votes: { votes: 0 },
      },
    },
  ];

  let gate: { onEnter: () => void; wait: Promise<void> } | null = null;

  const server: Server = createServer(async (req, res) => {
    const auth = req.headers.authorization;
    if (auth !== expectedAuth) {
      res.writeHead(401, { "content-type": "application/json" });
      res.end(JSON.stringify({ errorMessages: ["unauthorized"] }));
      return;
    }
    const url = new URL(req.url ?? "/", "http://127.0.0.1");
    const path = url.pathname;
    if (req.method === "POST") {
      for await (const _chunk of req) {
        // drain request body
      }
    }
    const send = (body: unknown) => {
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify(body));
    };

    if (req.method === "GET" && path === "/rest/api/3/myself") return send(userMira);
    if (req.method === "GET" && path === "/rest/api/3/field") return send([]);
    if (req.method === "GET" && path === "/rest/api/3/priority") return send([priorityMajor]);
    if (req.method === "GET" && path === "/rest/api/3/resolution") return send([]);
    if (req.method === "GET" && path === "/rest/api/3/project/search") {
      return send({ startAt: 0, maxResults: 50, total: 1, isLast: true, values: [project] });
    }
    if (req.method === "GET" && path === "/rest/api/3/issuetype/project") return send([taskType]);
    if (req.method === "GET" && path === "/rest/api/3/project/OPS") {
      if (gate) {
        const active = gate;
        gate = null;
        active.onEnter();
        await active.wait;
      }
      return send(project);
    }
    if (req.method === "GET" && path === "/rest/api/3/project/OPS/statuses") {
      return send([{ id: "10002", name: "Task", statuses: [statusTodo, statusDone] }]);
    }
    if (req.method === "GET" && path === "/rest/api/3/project/OPS/component") {
      return send({ startAt: 0, maxResults: 50, total: 0, isLast: true, values: [] });
    }
    if (req.method === "GET" && path === "/rest/api/3/project/OPS/version") {
      return send({ startAt: 0, maxResults: 50, total: 0, isLast: true, values: [] });
    }
    if (req.method === "POST" && path === "/rest/api/3/search/approximate-count") {
      return send({ count: issues.length });
    }
    if (req.method === "POST" && path === "/rest/api/3/search/jql") {
      return send({ issues, isLast: true });
    }
    if (req.method === "GET" && path.endsWith("/remotelink")) return send([]);
    res.writeHead(404, { "content-type": "application/json" });
    res.end(JSON.stringify({ errorMessages: ["not found"] }));
  });

  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  const { port } = server.address() as AddressInfo;
  const hostPort = `127.0.0.1:${port}`;
  return {
    url: `http://${hostPort}`,
    hostPort,
    token,
    email,
    blockNextProjectRead: () => {
      let onEnter = () => {};
      let release = () => {};
      const entered = new Promise<void>((r) => {
        onEnter = r;
      });
      const wait = new Promise<void>((r) => {
        release = r;
      });
      gate = { onEnter, wait };
      return { entered, release };
    },
    close: () =>
      new Promise<void>((resolveClose) => {
        server.close(() => resolveClose());
      }),
  };
}

async function waitForServer(url: string, proc: ReturnType<typeof spawn>) {
  const deadline = Date.now() + 20_000;
  while (Date.now() < deadline) {
    if (proc.exitCode !== null) throw new Error(`kura exited early with code ${proc.exitCode}`);
    try {
      const res = await fetch(`${url}/`);
      if (res.ok) return;
    } catch {
      // retry until healthy
    }
    await new Promise((r) => setTimeout(r, 100));
  }
  throw new Error("kura did not become ready in 20s");
}

const test = base.extend<{ fakeJira: FakeJiraHandle; appURL: string }>({
  fakeJira: [
    // biome-ignore lint/correctness/noEmptyPattern: Playwright fixture signature
    async ({}, use) => {
      const handle = await startFakeJira();
      try {
        await use(handle);
      } finally {
        await handle.close();
      }
    },
    { timeout: 30_000 },
  ],
  appURL: [
    async ({ fakeJira }, use) => {
      const binary = resolve(
        process.env.KURA_E2E_BINARY ?? join(import.meta.dirname, "..", "..", "bin", "kura"),
      );
      if (!existsSync(binary)) {
        throw new Error(`${binary} is missing. Run "make build" first.`);
      }
      const probe = createServer();
      probe.listen(0, "127.0.0.1");
      await once(probe, "listening");
      const port = (probe.address() as AddressInfo).port;
      await new Promise<void>((r) => probe.close(() => r()));
      const addr = `127.0.0.1:${port}`;
      const appURL = `http://${addr}`;
      const folder = mkdtempSync(join(tmpdir(), "kura-e2e-jira-"));
      const proc = spawn(binary, ["serve"], {
        cwd: folder,
        stdio: "ignore",
        env: {
          PATH: process.env.PATH,
          HOME: folder,
          KURA_ADDR: addr,
          KURA_DATA_DIR: join(folder, "data"),
          KURA_IMPORT_PRIVATE_HOSTS: fakeJira.hostPort,
        },
      });
      const exited = once(proc, "exit");
      try {
        await waitForServer(appURL, proc);
        await use(appURL);
      } finally {
        proc.kill("SIGTERM");
        await exited;
        rmSync(folder, { recursive: true, force: true });
      }
    },
    { timeout: 60_000 },
  ],
  baseURL: ({ appURL }, use) => use(appURL),
  storageState: signedOut,
});

test.skip(onPostgres, "Starts a local SQLite server allowlisting the fake Jira host");

test("moves a Jira project from connect through dry run, stop, resume, and report", async ({
  page,
  fakeJira,
}) => {
  await page.goto("/");
  await page.getByLabel("Name", { exact: true }).fill(admin.name);
  await page.getByLabel("Email").fill(admin.email);
  await page.getByLabel("Password").fill(password);
  await page.getByLabel("Workspace name").fill(workspaceName);
  await page.getByRole("button", { name: "Create account" }).click();
  await expect(page).toHaveURL(`/w/${slug}`);

  await page.goto(`/settings/w/${slug}/transfer`);
  await page.getByRole("link", { name: "Import from Jira" }).click();
  await expect(page).toHaveURL(`/settings/w/${slug}/transfer/jira`);

  // Refuses a private host not listed in KURA_IMPORT_PRIVATE_HOSTS.
  await page.getByLabel("Jira address").fill("http://10.0.0.9:8080");
  await page.getByLabel("Email address").fill(fakeJira.email);
  await page.getByLabel("API token").fill(fakeJira.token);
  await page.getByRole("button", { name: "Connect and load projects" }).click();
  await expect(page.getByRole("alert")).toContainText("KURA_IMPORT_PRIVATE_HOSTS");

  // Connects to the allowed local fake Jira and lists projects.
  await page.getByLabel("Jira address").fill(fakeJira.url);
  await page.getByRole("button", { name: "Connect and load projects" }).click();
  await expect(page.getByText("OPS · Operations")).toBeVisible();

  // Runs the dry run and shows mapping and manager-only controls off by default.
  await page.getByRole("button", { name: "Run check" }).click();
  await expect(page.getByText("Ready to import into a new private project.")).toBeVisible({
    timeout: 20_000,
  });
  await expect(
    page.getByRole("checkbox", { name: /Credit other people with their work/ }),
  ).not.toBeChecked();
  await expect(
    page.getByRole("checkbox", { name: /Only our own people wrote in this Jira/ }),
  ).not.toBeChecked();

  // Edits mapping and saves before starting.
  await page.getByLabel("Project key in Kura").fill("OPSX");
  await page.getByRole("button", { name: "Save mapping" }).click();
  await expect(page.getByText("Mapping saved.")).toBeVisible();

  // Starts the import, leaves mid-way, finds it again on Import and export, stops, resumes.
  const gate = fakeJira.blockNextProjectRead();
  await page.getByRole("button", { name: "Start import" }).click();
  await gate.entered;
  await expect(page.getByRole("button", { name: "Stop" })).toBeVisible();

  await page.goto(`/settings/w/${slug}/transfer`);
  const activeRow = page
    .getByRole("listitem")
    .filter({ hasText: "OPS → OPSX · Operations" })
    .filter({ hasText: "Import" });
  await expect(activeRow).toBeVisible();
  await activeRow.getByRole("link", { name: "Open" }).click();
  await expect(page.getByRole("button", { name: "Stop" })).toBeVisible();

  await page.getByRole("button", { name: "Stop" }).click();
  await expect(page.getByRole("button", { name: "Resume" })).toBeVisible();
  gate.release();

  await page.getByRole("button", { name: "Resume" }).click();
  await expect(page.getByRole("link", { name: "Open OPSX" })).toBeVisible({ timeout: 20_000 });
  await expect(page.getByRole("heading", { name: "Import report" })).toBeVisible();

  // Opens the imported project and verifies issues arrived with their Jira numbers.
  await page.getByRole("link", { name: "Open OPSX" }).click();
  await expect(page.getByText("Set up monitoring alerts")).toBeVisible();
  await expect(page.getByText("Rotate staging certificates")).toBeVisible();
});
