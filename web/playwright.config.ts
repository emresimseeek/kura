import { defineConfig, devices } from "@playwright/test";
import { onPostgres, origin, port, session } from "./e2e/env";

export default defineConfig({
  testDir: "e2e",
  outputDir: "test-results",
  fullyParallel: true,
  forbidOnly: Boolean(process.env.CI),
  retries: 0,
  // A layout does not depend on the database.
  grepInvert: onPostgres ? /@layout/ : undefined,
  workers: process.env.CI ? 2 : 4,
  reporter: "list",
  use: {
    baseURL: origin,
    locale: "en-US",
    timezoneId: "UTC",
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
  webServer: {
    command: "node e2e/server.ts",
    url: `${origin}/api/v1/instance`,
    env: { KURA_ADDR: `127.0.0.1:${port}` },
    // Never test against a server that somebody else started.
    reuseExistingServer: false,
    gracefulShutdown: { signal: "SIGTERM", timeout: 5000 },
    stdout: "ignore",
    stderr: process.env.KURA_E2E_LOG ? "pipe" : "ignore",
  },
  projects: [
    { name: "setup", testMatch: "**/*.setup.ts" },
    {
      name: "chromium",
      use: { ...devices["Desktop Chrome"], storageState: session },
      dependencies: ["setup"],
    },
  ],
});
