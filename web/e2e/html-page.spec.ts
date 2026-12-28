import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { admin, origin, slug } from "./env";
import { expect, signedIn, signedOut, test } from "./test";

async function startProbe() {
  const hits: string[] = [];
  const server = createServer((req, res) => {
    hits.push(`${req.method} ${req.url}`);
    res.writeHead(200, { "Content-Type": "text/plain", "Access-Control-Allow-Origin": "*" });
    res.end("probe-hit");
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address() as AddressInfo;
  return {
    hits,
    url: `http://127.0.0.1:${port}`,
    wsUrl: `ws://127.0.0.1:${port}/ws`,
    close: () => new Promise<void>((resolve) => server.close(() => resolve())),
  };
}

test("isolates hostile HTML page inside wiki iframe, full-size dialog, and direct open", async ({
  page,
  api,
  browser,
}) => {
  const probe = await startProbe();
  try {
    const project = await api.createProject();
    const hostile = `<!doctype html>
<html>
<head>
  <style>
    body { font-family: sans-serif; padding: 24px; color: #111; }
    .card { max-width: 420px; border: 1px solid #d4d4d8; border-radius: 8px; padding: 16px; }
  </style>
</head>
<body>
  <div class="card">
    <h1>Quarterly Latency Report</h1>
    <p>P95 latency dropped from 420 ms to 180 ms after caching.</p>
    <form id="f" action="${probe.url}/form" method="POST">
      <input name="secret" value="x">
      <button type="submit">Send</button>
    </form>
    <a id="top-link" href="${probe.url}/top" target="_top">Leave</a>
    <img src="${probe.url}/img.png" alt="probe">
    <pre id="results">running</pre>
  </div>
  <script>
    const out = {};
    function check(name, fn) {
      try {
        out[name] = fn();
      } catch (e) {
        out[name] = "blocked:" + (e && e.name ? e.name : String(e));
      }
    }
    check("origin", () => String(window.origin));
    check("cookie", () => document.cookie);
    check("parentDoc", () => String(window.parent.document.title));
    check("topLocation", () => { window.top.location = "${probe.url}/top-js"; return "navigated"; });
    check("localStorage", () => window.localStorage.length);
    check("sessionStorage", () => window.sessionStorage.length);
    check("indexedDB", () => { window.indexedDB.open("x"); return "opened"; });
    check("popup", () => { const w = window.open("${probe.url}/popup"); return w ? "opened" : "null"; });
    check("formSubmit", () => { document.getElementById("f").submit(); return "submitted"; });
    const asyncDone = Promise.all([
      fetch("${origin}/api/v1/me", { credentials: "include" }).then((r) => "status:" + r.status).catch((e) => "blocked:" + e.name),
      fetch("${probe.url}/fetch").then((r) => "status:" + r.status).catch((e) => "blocked:" + e.name),
      new Promise((resolve) => {
        try {
          const x = new XMLHttpRequest();
          x.open("GET", "${probe.url}/xhr");
          x.onload = () => resolve("status:" + x.status);
          x.onerror = () => resolve("blocked:onerror");
          x.send();
        } catch (e) {
          resolve("blocked:" + e.name);
        }
      }),
      new Promise((resolve) => {
        try {
          const ws = new WebSocket("${probe.wsUrl}");
          ws.onopen = () => { ws.close(); resolve("opened"); };
          ws.onerror = () => resolve("blocked:onerror");
        } catch (e) {
          resolve("blocked:" + e.name);
        }
      }),
    ]).then(([apiFetch, extFetch, xhr, ws]) => {
      out.apiFetch = apiFetch;
      out.extFetch = extFetch;
      out.xhr = xhr;
      out.ws = ws;
      document.getElementById("results").textContent = JSON.stringify(out);
    });
    void asyncDone;
  </script>
</body>
</html>`;

    const created = await api.post<{ id: string }>(`/spaces/${project.space_id}/pages`, {
      title: "Hostile Report",
      kind: "html",
      body: hostile,
    });
    const metaPage = await api.post<{ id: string }>(`/spaces/${project.space_id}/pages`, {
      title: "Meta Refresh Report",
      kind: "html",
      body: `<!doctype html><html><head><meta http-equiv="refresh" content="0;url=${probe.url}/meta"></head><body><p>Refresh probe</p></body></html>`,
    });

    // Hostile probes intentionally emit CSP/sandbox console errors, so run them in their own context.
    const iso = await signedIn(browser, admin.email);
    const isoErrors: string[] = [];
    iso.on("pageerror", (err) => isoErrors.push(err.message));
    iso.on("console", (msg) => {
      if (msg.type() === "error") isoErrors.push(msg.text());
    });
    try {
      await iso.goto(`/w/${slug}/p/${project.key}/wiki/${created.id}`);
      await expect(iso.getByText("Uploaded HTML file by")).toBeVisible();

      const frame = iso.frameLocator('iframe[sandbox="allow-scripts"]');
      await expect(frame.locator("#results")).not.toHaveText("running");
      const raw = await frame.locator("#results").textContent();
      const results = JSON.parse(raw ?? "{}") as Record<string, unknown>;

      expect(results.origin).toBe("null");
      expect(String(results.cookie)).toMatch(/^blocked:/);
      expect(String(results.parentDoc)).toMatch(/^blocked:/);
      expect(String(results.topLocation)).toMatch(/^blocked:/);
      expect(String(results.localStorage)).toMatch(/^blocked:/);
      expect(String(results.sessionStorage)).toMatch(/^blocked:/);
      expect(String(results.indexedDB)).toMatch(/^blocked:/);
      expect(results.popup).toBe("null");
      expect(results.apiFetch).toBe("blocked:TypeError");
      expect(results.extFetch).toBe("blocked:TypeError");
      expect(results.xhr).toBe("blocked:onerror");
      expect(String(results.ws)).toMatch(/^blocked:/);

      await frame
        .locator("#top-link")
        .click({ force: true })
        .catch(() => {});
      // Another site is asked about first, and nothing is loaded before the answer.
      const question = iso.getByRole("alertdialog");
      await expect(question).toContainText(`${probe.url}/top`);
      await question.getByRole("button", { name: "Cancel" }).click();
      await expect(question).toBeHidden();
      expect(iso.url()).toContain(`/wiki/${created.id}`);
      expect(probe.hits).toEqual([]);
      expect(isoErrors.some((line) => line.includes("img-src data: blob:"))).toBe(true);
      expect(isoErrors.some((line) => line.includes("allow-forms"))).toBe(true);
      expect(isoErrors.some((line) => line.includes("allow-popups"))).toBe(true);
      expect(isoErrors.some((line) => line.includes("allow-top-navigation"))).toBe(true);

      // "Open full size" keeps the page inside Kura in a sandboxed full-window dialog.
      await iso.getByRole("button", { name: "Open full size" }).click();
      const dialog = iso.getByRole("dialog");
      await expect(dialog).toBeVisible();
      await expect(dialog.locator("span", { hasText: "Uploaded HTML file by" })).toBeVisible();
      const fullFrame = dialog.frameLocator('iframe[sandbox="allow-scripts"]');
      await expect(fullFrame.locator("#results")).not.toHaveText("running");
      const fullResults = JSON.parse(
        (await fullFrame.locator("#results").textContent()) ?? "{}",
      ) as Record<string, unknown>;
      expect(fullResults.origin).toBe("null");
      expect(String(fullResults.cookie)).toMatch(/^blocked:/);
      expect(fullResults.apiFetch).toBe("blocked:TypeError");
      await dialog.getByRole("button", { name: "Close" }).click();
      await expect(dialog).toBeHidden();

      // Meta refresh inside the wiki iframe is blocked by the parent's frame-src policy.
      isoErrors.length = 0;
      await iso.goto(`/w/${slug}/p/${project.key}/wiki/${metaPage.id}`);
      await expect.poll(() => isoErrors.some((line) => line.includes("frame-src"))).toBe(true);
      expect(iso.url()).toContain(`/wiki/${metaPage.id}`);
      expect(probe.hits).toEqual([]);

      // Direct browser navigation (Sec-Fetch-Dest: document) redirects into Kura instead of a bare tab.
      for (const id of [created.id, metaPage.id]) {
        await iso.goto(`/api/v1/html-pages/${id}`);
        await expect(iso).toHaveURL(new RegExp(`/w/${slug}/p/${project.key}/wiki/${id}$`));
        expect(probe.hits).toEqual([]);
      }

      // Non-document iframe request keeps exact sandbox CSP and cache/cookie headers.
      const iframeRes = await iso.request.get(`${origin}/api/v1/html-pages/${created.id}`, {
        headers: { "Sec-Fetch-Dest": "iframe" },
      });
      expect(iframeRes.status()).toBe(200);
      expect(iframeRes.headers()["content-security-policy"]).toContain("sandbox allow-scripts");
      expect(iframeRes.headers()["cache-control"]).toBe("private, no-store");
      expect(iframeRes.headers()["x-content-type-options"]).toBe("nosniff");
      expect(iframeRes.headers()["set-cookie"]).toBeUndefined();
    } finally {
      await iso.context().close();
    }

    // Clean HTML page renders with zero console/CSP errors under the default noErrors fixture.
    const cleanPage = await api.post<{ id: string }>(`/spaces/${project.space_id}/pages`, {
      title: "Latency Report",
      kind: "html",
      body: "<!doctype html><html><body><h1>Weekly Service Latency</h1></body></html>",
    });
    await page.goto(`/w/${slug}/p/${project.key}/wiki/${cleanPage.id}`);
    await expect(
      page
        .frameLocator('iframe[sandbox="allow-scripts"]')
        .getByRole("heading", { name: "Weekly Service Latency" }),
    ).toBeVisible();

    // Unauthenticated browser context cannot read the HTML page document.
    const anon = await browser.newContext({ storageState: signedOut });
    try {
      const anonRes = await anon.request.get(`${origin}/api/v1/html-pages/${created.id}`);
      expect(anonRes.status()).toBe(401);
    } finally {
      await anon.close();
    }
  } finally {
    await probe.close();
  }
});

test("opens the links of an HTML page outside of its frame", async ({ page, api }) => {
  const probe = await startProbe();
  try {
    const project = await api.createProject();
    const create = (title: string, body: string) =>
      api.post<{ id: string }>(`/spaces/${project.space_id}/pages`, { title, kind: "html", body });
    const target = await create("New Report", "<!doctype html><h1>New numbers</h1>");
    const old = await create(
      "Old Report",
      `<!doctype html><a href="#end">Jump</a> <a href="/p/${target.id}"><b>Newer one</b></a>
       <a href="${probe.url}/site">Elsewhere</a><h2 id="end" style="margin-top:3000px">The end</h2>`,
    );
    await page.goto(`/w/${slug}/p/${project.key}/wiki/${old.id}`);
    await page.getByRole("button", { name: "Open full size" }).click();
    const frame = page.getByRole("dialog").frameLocator("iframe");

    await frame.getByRole("link", { name: "Jump" }).click();
    await expect(frame.getByRole("heading", { name: "The end" })).toBeInViewport();

    await frame.getByRole("link", { name: "Elsewhere" }).click();
    const opened = page.waitForEvent("popup");
    await page.getByRole("alertdialog").getByRole("button", { name: "Open" }).click();
    await expect((await opened).getByText("probe-hit")).toBeVisible();

    await frame.getByRole("link", { name: "Newer one" }).click();
    await expect(page).toHaveURL(new RegExp(`/wiki/${target.id}$`));
    await expect(
      page.frameLocator("iframe").getByRole("heading", { name: "New numbers" }),
    ).toBeVisible();
  } finally {
    await probe.close();
  }
});
