import { join } from "node:path";

/** Set KURA_E2E_PORT to run several suites side by side. */
export const port = Number(process.env.KURA_E2E_PORT ?? 18090);
export const origin = `http://127.0.0.1:${port}`;

/** Set KURA_E2E_DATABASE_URL to an empty PostgreSQL database to test on that instead of SQLite. */
export const onPostgres = Boolean(process.env.KURA_E2E_DATABASE_URL);

/** Cookies of the administrator, written by first-run.setup.ts. */
export const session = join(import.meta.dirname, "..", "test-results", `session-${port}.json`);

/** People and names of test/seed. Every account has the same password. */
export const password = "made-up-password-1";
export const admin = { name: "Nerissa Vell", email: "nerissa.vell@example.com" };
export const member = { name: "Selin Arvas", email: "selin.arvas@example.com" };
export const workspaceName = "Tarnwick Goods";
export const slug = "tarnwick-goods";
