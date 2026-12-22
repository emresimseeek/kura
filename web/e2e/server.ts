// Runs the real binary on an empty folder. Playwright starts it, see playwright.config.ts.
import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

const binary = resolve(
  process.env.KURA_E2E_BINARY ?? join(import.meta.dirname, "..", "..", "bin", "kura"),
);
if (!existsSync(binary)) {
  console.error(`${binary} is missing. Run "make build" first.`);
  process.exit(1);
}

const folder = mkdtempSync(join(tmpdir(), "kura-e2e-"));
const server = spawn(binary, ["serve"], {
  cwd: folder,
  stdio: "inherit",
  env: {
    PATH: process.env.PATH,
    HOME: folder,
    // Not where the browser is: a date taken from the server comes out wrong for some hours.
    TZ: "America/St_Johns",
    KURA_ADDR: process.env.KURA_ADDR,
    KURA_DATA_DIR: join(folder, "data"),
    KURA_DATABASE_URL: process.env.KURA_E2E_DATABASE_URL ?? "",
    // The receiver of agents.spec.ts runs on this machine.
    KURA_ALLOW_PRIVATE_WEBHOOKS: "true",
  },
});
server.on("exit", (code) => {
  rmSync(folder, { recursive: true, force: true });
  process.exit(code ?? 0);
});
for (const signal of ["SIGINT", "SIGTERM"] as const) process.on(signal, () => server.kill(signal));
