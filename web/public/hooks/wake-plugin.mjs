// Kura wake plugin for OpenCode 2.
// Place in ~/.config/opencode/plugins/kura-wake.js with wake-url and wake-key (mode 0600)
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
  const dir = process.env.KURA_WAKE_DIR || join(homedir(), ".config", "kura", "opencode");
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
  const items = data.items ?? [];
  const q = data.questions ?? 0;
  const p = data.plans ?? 0;
  const n = data.news ?? 0;
  const wParts = [];
  if (q > 0) wParts.push(q === 1 ? "1 question" : `${q} questions`);
  if (p > 0) wParts.push(p === 1 ? "1 plan" : `${p} plans`);
  const wWhat = wParts.join(" and ");
  const nWhat = n === 1 ? "1 answer or message" : `${n} answers or messages`;
  const wItems = items.filter((it) => it.kind === "question" || it.kind === "plan");
  const nItems = items.filter((it) => it.kind !== "question" && it.kind !== "plan");
  const wKeys = wItems
    .slice(0, 10)
    .map((it) => it.key || it.id || "")
    .filter(Boolean)
    .join(", ");
  const nKeys = nItems
    .slice(0, 10)
    .map((it) => it.key || it.id || "")
    .filter(Boolean)
    .join(", ");
  const hasStandalone = wItems.some((it) => !it.key || it.key === it.id);
  const otherProjects = [];
  for (const it of items) {
    const op = it?.other_project;
    if (typeof op === "string" && op && !otherProjects.includes(op)) {
      otherProjects.push(op);
    }
  }
  const otherShown = otherProjects.slice(0, 10);
  const otherTail =
    otherShown.length === 1
      ? ` This is about project ${otherShown[0]}, not about this folder.`
      : otherShown.length > 1
        ? ` This is about projects ${otherShown.join(", ")}, not about this folder.`
        : "";
  const wTail = wKeys ? `: ${wKeys}` : "";
  const nTail = nKeys ? `: ${nKeys}` : "";
  if (q + p > 0 && n > 0) {
    return `Kura: ${wWhat} waiting for your owner${wTail}; ${nWhat} for you${nTail}. Call list_notifications and get_task to read them.${otherTail}`;
  }
  if (n > 0) {
    const pron = n === 1 ? "it" : "them";
    return `Kura: ${nWhat} for you${nTail}. Call list_notifications to read ${pron}.${otherTail}`;
  }
  if (hasStandalone) {
    return `Kura: ${wWhat} waiting for your owner${wTail}. Call list_notifications or get_task with question_id to inspect.${otherTail}`;
  }
  return `Kura: ${wWhat} waiting for your owner${wTail}. Call get_task to inspect.${otherTail}`;
}

function deriveWroteUrl(pollUrl) {
  if (pollUrl.endsWith("/api/v1/wake/poll")) {
    return `${pollUrl.slice(0, -"/api/v1/wake/poll".length)}/api/v1/wake/wrote`;
  }
  if (pollUrl.endsWith("/api/v1/wake/poll/")) {
    return `${pollUrl.slice(0, -"/api/v1/wake/poll/".length)}/api/v1/wake/wrote`;
  }
  if (pollUrl.endsWith("/api/v1/wake/wrote")) return pollUrl;
  return "";
}

function hasToolError(obj) {
  if (!obj || typeof obj !== "object") return false;
  if (obj.isError === true || obj.is_error === true) return true;
  const err = obj.error;
  return err !== undefined && err !== null && err !== false && String(err) !== "";
}

function unwrapResponse(val) {
  if (typeof val === "string") {
    try {
      const parsed = JSON.parse(val);
      return parsed && typeof parsed === "object" && !Array.isArray(parsed) ? parsed : null;
    } catch {
      return null;
    }
  }
  if (Array.isArray(val)) {
    for (const item of val) {
      if (
        item &&
        typeof item === "object" &&
        item.type === "text" &&
        typeof item.text === "string"
      ) {
        const parsed = unwrapResponse(item.text);
        if (parsed) return parsed;
      }
    }
    return null;
  }
  if (val && typeof val === "object") {
    if (val.isError === true || val.is_error === true) return val;
    if (
      val.structuredContent &&
      typeof val.structuredContent === "object" &&
      !Array.isArray(val.structuredContent)
    ) {
      return val.structuredContent;
    }
    if (
      (val.question && typeof val.question === "object") ||
      (val.plan && typeof val.plan === "object") ||
      (val.comment && typeof val.comment === "object") ||
      (val.task && typeof val.task === "object")
    ) {
      return val;
    }
    if (Array.isArray(val.content)) return unwrapResponse(val.content);
    return val;
  }
  return null;
}

function firstString(...vals) {
  for (const v of vals) {
    if (typeof v === "string" && v) return v;
  }
  return "";
}

function wrotePayload(event, repo) {
  if (event?.status !== "completed" || !event.sessionID) return null;
  const names = [event.info?.name, event.tool].filter((v) => typeof v === "string" && v);
  let kind = "";
  for (const name of names) {
    if (/(?:^|[_.])(ask_question|answer_question)$/.test(name)) {
      kind = "q";
      break;
    }
    if (/(?:^|[_.])message_agent$/.test(name)) {
      kind = "m";
      break;
    }
    if (/(?:^|[_.])claim_task$/.test(name)) {
      kind = "c";
      break;
    }
  }
  if (!kind) return null;
  const result = event.result;
  if (!result || typeof result !== "object" || hasToolError(result)) return null;
  const resp = unwrapResponse(result.output) ?? unwrapResponse(result.content);
  if (!resp || hasToolError(resp)) return null;
  const input =
    event.input && typeof event.input === "object" && !Array.isArray(event.input)
      ? event.input
      : {};
  if (kind === "q") {
    const qid = firstString(resp.question?.id, resp.plan?.id, input.question_id);
    if (qid) return { session_id: event.sessionID, repo, question_id: qid };
    const tid = firstString(input.task_id);
    if (tid) return { session_id: event.sessionID, repo, task_id: tid };
    return null;
  }
  if (kind === "c") {
    const tid = firstString(resp.task?.id, resp.task?.key);
    if (tid) return { session_id: event.sessionID, repo, task_id: tid, claim: true };
    return null;
  }
  const tid = firstString(resp.comment?.issue_id, input.task, input.task_id);
  if (tid) return { session_id: event.sessionID, repo, task_id: tid };
  return null;
}

const retryDelays = [2_000, 15_000, 30_000];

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
    const wroteUrl = deriveWroteUrl(cfg.url);

    const reportWrote = (event) => {
      if (!wroteUrl || root.signal.aborted) return;
      const body = wrotePayload(event, repo);
      if (!body) return;
      const ctrl = new AbortController();
      const onRootAbort = () => ctrl.abort();
      root.signal.addEventListener("abort", onRootAbort, { once: true });
      const timer = setTimeout(() => ctrl.abort(), 5_000);
      timer.unref?.();
      void fetch(wroteUrl, {
        method: "POST",
        headers: {
          Authorization: `Bearer ${cfg.key}`,
          "Content-Type": "application/json",
        },
        body: JSON.stringify(body),
        signal: ctrl.signal,
      })
        .catch(() => {})
        .finally(() => {
          clearTimeout(timer);
          root.signal.removeEventListener("abort", onRootAbort);
        });
    };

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
              if (errs >= retryDelays.length) return;
              await sleep(retryDelays[errs], ctrl.signal);
              errs += 1;
              continue;
            }
            active = false;
            if (res.status === 401 || res.status === 403 || res.status === 404) return;
            if (!res.ok) {
              if (errs >= retryDelays.length) return;
              await sleep(retryDelays[errs], ctrl.signal);
              errs += 1;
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

    if (wroteUrl && typeof ctx.tool?.hook === "function") {
      try {
        await ctx.tool.hook("execute.after", (event) => {
          reportWrote(event);
        });
      } catch {
        // Silent if the host does not support execute.after.
      }
    }

    void (async () => {
      try {
        for await (const event of ctx.event.subscribe({
          types: [
            "session.created",
            "session.idle",
            "session.execution.succeeded",
            "session.execution.failed",
            "session.execution.interrupted",
            "session.deleted",
          ],
          signal: root.signal,
        })) {
          const sid =
            event?.data?.sessionID ??
            event?.properties?.sessionID ??
            event?.sessionID ??
            event?.data?.info?.id ??
            event?.properties?.info?.id;
          if (!sid) continue;
          if (event.type === "session.deleted") {
            stopWaiter(sid);
          } else if (
            event.type === "session.created" ||
            event.type === "session.idle" ||
            event.type === "session.execution.succeeded" ||
            event.type === "session.execution.failed" ||
            (event.type === "session.execution.interrupted" && event?.data?.reason !== "shutdown")
          ) {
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
