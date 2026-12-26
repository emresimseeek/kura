// Kura wake plugin for OpenCode (not yet tried live).
// Place in ~/.config/opencode/plugins/wake-plugin.mjs with wake-url and wake-key (mode 0600)
// in ~/.config/kura/ (or KURA_WAKE_DIR).
import { execFile } from "node:child_process";
import { readFile, stat } from "node:fs/promises";
import { homedir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";

const execFileAsync = promisify(execFile);

function stripRepoUrl(raw) {
  const s = (raw ?? "").trim();
  if (!s) return "";
  if (s.includes("://")) {
    try {
      const u = new URL(s);
      u.username = "";
      u.password = "";
      u.search = "";
      u.hash = "";
      u.pathname = u.pathname.replace(/\/+$/, "").replace(/\.git$/i, "");
      return u.toString();
    } catch {
      return "";
    }
  }
  const clean = s.split(/[?#]/, 1)[0] ?? "";
  const noUser = clean.includes("@") ? clean.slice(clean.lastIndexOf("@") + 1) : clean;
  const scp = noUser.match(/^([^:/]+):(.+)$/);
  const joined = scp ? `${scp[1]}/${scp[2]}` : noUser;
  return joined.replace(/\/+$/, "").replace(/\.git$/i, "");
}

async function readWakeConfig() {
  const dir = process.env.KURA_WAKE_DIR || join(homedir(), ".config", "kura");
  const urlPath = join(dir, "wake-url");
  const keyPath = join(dir, "wake-key");
  try {
    const info = await stat(keyPath);
    if (process.platform !== "win32" && (info.mode & 0o077) !== 0) return null;
    const url = (process.env.KURA_WAKE_URL || (await readFile(urlPath, "utf8"))).trim();
    const key = (await readFile(keyPath, "utf8")).trim();
    if (!url || !key || !/^https?:\/\//.test(url)) return null;
    return { url, key };
  } catch {
    return null;
  }
}

async function readRepo(directory) {
  if (!directory) return "";
  try {
    const { stdout } = await execFileAsync(
      "git",
      ["-C", directory, "remote", "get-url", "origin"],
      {
        timeout: 3000,
      },
    );
    return stripRepoUrl(stdout);
  } catch {
    return "";
  }
}

function formatNotice(data) {
  if (!data || (data.count ?? 0) <= 0) return "";
  const parts = [];
  if ((data.questions ?? 0) > 0) {
    parts.push(data.questions === 1 ? "1 question" : `${data.questions} questions`);
  }
  if ((data.plans ?? 0) > 0) {
    parts.push(data.plans === 1 ? "1 plan" : `${data.plans} plans`);
  }
  const what = parts.join(" and ") || `${data.count} items`;
  const keys = (data.items ?? [])
    .slice(0, 10)
    .map((it) => it.key || it.id || "")
    .filter(Boolean);
  if (keys.length > 0) {
    return `Kura: ${what} waiting for your owner: ${keys.join(", ")}. Call get_task to inspect.`;
  }
  return `Kura: ${what} waiting for your owner. Call get_task to inspect.`;
}

function sleep(ms, signal) {
  return new Promise((resolve) => {
    const timer = setTimeout(resolve, ms);
    signal.addEventListener(
      "abort",
      () => {
        clearTimeout(timer);
        resolve();
      },
      { once: true },
    );
  });
}

export default {
  id: "kura-wake",
  async setup(ctx) {
    const cfg = await readWakeConfig();
    if (!cfg) return () => {};

    const root = new AbortController();
    const waiters = new Map();
    const repo = await readRepo(ctx.location?.directory);

    const stopWaiter = (sessionID) => {
      const prev = waiters.get(sessionID);
      if (prev) {
        prev.abort();
        waiters.delete(sessionID);
      }
    };

    const startWaiter = (sessionID) => {
      if (!sessionID || root.signal.aborted) return;
      stopWaiter(sessionID);
      const ctrl = new AbortController();
      waiters.set(sessionID, ctrl);

      const onRootAbort = () => ctrl.abort();
      root.signal.addEventListener("abort", onRootAbort, { once: true });

      void (async () => {
        let active = true;
        let errs = 0;
        try {
          while (!ctrl.signal.aborted) {
            let res;
            try {
              res = await fetch(cfg.url, {
                method: "POST",
                headers: {
                  Authorization: `Bearer ${cfg.key}`,
                  "Content-Type": "application/json",
                },
                body: JSON.stringify({
                  session_id: sessionID,
                  repo,
                  wait_seconds: 25,
                  active,
                }),
                signal: ctrl.signal,
              });
            } catch {
              if (ctrl.signal.aborted) return;
              errs += 1;
              if (errs >= 3) return;
              await sleep(errs * 15_000, ctrl.signal);
              continue;
            }
            active = false;
            if (res.status === 401 || res.status === 403 || res.status === 404) return;
            if (!res.ok) {
              errs += 1;
              if (errs >= 3) return;
              await sleep(errs * 15_000, ctrl.signal);
              continue;
            }
            errs = 0;
            const data = await res.json().catch(() => null);
            if (!data || data.replaced) return;
            const notice = formatNotice(data);
            if (notice) {
              await ctx.session.prompt({ sessionID, text: notice }).catch(() => {});
              return;
            }
          }
        } finally {
          root.signal.removeEventListener("abort", onRootAbort);
          if (waiters.get(sessionID) === ctrl) waiters.delete(sessionID);
        }
      })();
    };

    void (async () => {
      try {
        for await (const event of ctx.event.subscribe({
          types: ["session.created", "session.idle", "session.deleted"],
          signal: root.signal,
        })) {
          const sid =
            event?.properties?.sessionID ?? event?.sessionID ?? event?.properties?.info?.id;
          if (!sid) continue;
          if (event.type === "session.deleted") {
            stopWaiter(sid);
          } else if (event.type === "session.created" || event.type === "session.idle") {
            startWaiter(sid);
          }
        }
      } catch {
        // Silent teardown on abort or unsupported event stream.
      }
    })();

    return () => {
      root.abort();
      for (const ctrl of waiters.values()) ctrl.abort();
      waiters.clear();
    };
  },
};
