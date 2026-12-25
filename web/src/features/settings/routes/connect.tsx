import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { Check, Copy } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { api } from "@/api/client";
import { keys } from "@/api/keys";
import type { ApiKey } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { ProgramLogo } from "@/components/agent-programs";
import { Button } from "@/components/ui/button";
import { lastWorkspace } from "@/features/shell/scope";
import { t } from "@/i18n";
import { copyText } from "@/lib/clipboard";
import { isWindows } from "@/lib/platform";
import { cn } from "@/lib/utils";
import { useKeyOwners } from "../components/key-parts";
import {
  type ConnectProgramId,
  connectPrograms,
  findConnectProgram,
  getProgramInstructions,
  lastConnectProgram,
  type ProgramInstructions,
  parseConnectProgram,
  resolveConnectState,
} from "../connect-programs";
import { SettingsPage } from "../settings-page";

const pollIntervalMs = 3_000;
const pollMaxMs = 10 * 60_000;
const connectKeysQueryKey = [...keys.apiKeys, "connect"] as const;

export default function ConnectRoute() {
  const { program: rawProgram } = useSearch({ strict: false }) as { program?: string };
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const owners = useKeyOwners();
  const workspaces = useWorkspaces().data ?? [];

  const [selected, setSelected] = useState<ConnectProgramId>(
    () => parseConnectProgram(rawProgram) ?? lastConnectProgram.get(),
  );
  // The newest connection that was there before, in the time of the server: the clock of this
  // computer can be wrong.
  const newestBefore = useRef<number | undefined>(undefined);
  const [pollStartedAt, setPollStartedAt] = useState(() => Date.now());
  const [stopped, setStopped] = useState(false);
  const [visible, setVisible] = useState(() => document.visibilityState !== "hidden");
  const seenUnknownOwners = useRef(new Set<string>());

  useEffect(() => {
    const parsed = parseConnectProgram(rawProgram);
    if (parsed) setSelected(parsed);
  }, [rawProgram]);

  const ownersById = useMemo(() => new Map(owners.map((owner) => [owner.id, owner])), [owners]);

  const program = findConnectProgram(selected);
  const instructions = useMemo(
    () => getProgramInstructions(selected, window.location.origin, isWindows),
    [selected],
  );

  const pollQuery = useQuery({
    queryKey: connectKeysQueryKey,
    queryFn: async ({ signal }) => {
      const found = await api.get<ApiKey[]>("/me/api-keys", { agents: true }, signal);
      newestBefore.current ??= Math.max(0, ...found.map((key) => key.created_at));
      return found;
    },
    // An answer from before this page was opened would count as what was there.
    gcTime: 0,
    refetchInterval: (query) =>
      stopped ||
      !visible ||
      resolveConnectState(query.state.data, selected, newestBefore.current, ownersById) ===
        "connected"
        ? false
        : pollIntervalMs,
    refetchIntervalInBackground: false,
  });

  const state = resolveConnectState(pollQuery.data, selected, newestBefore.current, ownersById);
  const connected = state === "connected";

  // Re-fetch workspace members once when a brand-new connection points to an agent not cached yet.
  useEffect(() => {
    if (!pollQuery.data) return;
    let sawUnknown = false;
    for (const key of pollQuery.data) {
      if (
        key.created_at <= (newestBefore.current ?? 0) ||
        key.revoked_at !== null ||
        key.kind === "key"
      )
        continue;
      if (ownersById.has(key.user_id) || seenUnknownOwners.current.has(key.user_id)) continue;
      seenUnknownOwners.current.add(key.user_id);
      sawUnknown = true;
    }
    if (sawUnknown) {
      void queryClient.invalidateQueries({
        predicate: (query) => query.queryKey[0] === "workspace" && query.queryKey[2] === "members",
      });
    }
  }, [pollQuery.data, ownersById, queryClient]);

  // Pause polling when hidden; stop after 10 minutes of wall-clock waiting.
  useEffect(() => {
    const onVisibilityChange = () => {
      const nextVisible = document.visibilityState !== "hidden";
      setVisible(nextVisible);
      if (nextVisible && !connected && !stopped) {
        if (Date.now() - pollStartedAt >= pollMaxMs) {
          setStopped(true);
        } else {
          void pollQuery.refetch();
        }
      }
    };
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => document.removeEventListener("visibilitychange", onVisibilityChange);
  }, [connected, stopped, pollStartedAt, pollQuery.refetch]);

  useEffect(() => {
    if (connected || stopped) return;
    const remaining = pollMaxMs - (Date.now() - pollStartedAt);
    if (remaining <= 0) {
      setStopped(true);
      return;
    }
    const timer = window.setTimeout(() => setStopped(true), remaining);
    return () => window.clearTimeout(timer);
  }, [connected, stopped, pollStartedAt]);

  const targetWorkspace =
    workspaces.find((workspace) => workspace.slug === lastWorkspace.get()) ?? workspaces[0];

  const selectProgram = (next: ConnectProgramId) => {
    setSelected(next);
    lastConnectProgram.set(next);
    const meta = findConnectProgram(next);
    void navigate({
      to: "/settings/connect",
      search: { program: meta.queryValue },
      replace: true,
    });
  };

  const checkAgain = () => {
    setPollStartedAt(Date.now());
    setStopped(false);
    void pollQuery.refetch();
  };

  const stepTwoTitle =
    instructions.kind === "command"
      ? t("settings.connect.stepCommand")
      : instructions.kind === "config"
        ? t("settings.connect.stepConfig", {
            file: instructions.filePath.split(/[/\\]/).pop() ?? instructions.filePath,
          })
        : instructions.kind === "config_and_command"
          ? t("settings.connect.stepConfigAndCommand", {
              file: instructions.filePath.split(/[/\\]/).pop() ?? instructions.filePath,
            })
          : t("settings.connect.stepUrl");

  const programName = program.label();

  return (
    <SettingsPage title={t("settings.page.connect")}>
      <div className="grid w-full max-w-[760px] gap-9 py-2">
        <Step number={1} title={t("settings.connect.stepProgram")}>
          <div
            role="tablist"
            aria-label={t("settings.connect.stepProgram")}
            className="flex flex-wrap gap-2"
          >
            {connectPrograms.map((item) => {
              const active = item.id === selected;
              return (
                <button
                  key={item.id}
                  type="button"
                  role="tab"
                  aria-selected={active}
                  onClick={() => selectProgram(item.id)}
                  className={cn(
                    "inline-flex h-10 shrink-0 items-center gap-2.5 rounded-[9px] border px-3.5 text-sm outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring",
                    active
                      ? "border-foreground/50 bg-muted/70 text-foreground"
                      : "border-border text-muted-foreground hover:bg-muted/40 hover:text-foreground",
                  )}
                >
                  {item.id !== "other" && <ProgramLogo program={item.id} className="size-4" />}
                  <span>{item.label()}</span>
                </button>
              );
            })}
          </div>
        </Step>

        <Step number={2} title={stepTwoTitle}>
          <InstructionsView instructions={instructions} programId={selected} />
        </Step>

        <Step number={3} title={t("settings.connect.stepAllow")}>
          <div className="grid gap-2">
            {selected === "antigravity" && (
              <p className="text-muted-foreground">{t("settings.connect.antigravityPasteCode")}</p>
            )}
            <StatusLine
              state={state}
              stopped={stopped}
              programId={selected}
              programName={programName}
              connectedProgramsHref={
                targetWorkspace
                  ? `/settings/w/${encodeURIComponent(targetWorkspace.slug)}/connected-programs`
                  : undefined
              }
              onCheckAgain={checkAgain}
            />
          </div>
        </Step>
      </div>
    </SettingsPage>
  );
}

function Step({
  number,
  title,
  children,
}: {
  number: number;
  title: string;
  children: React.ReactNode;
}) {
  return (
    <section className="grid min-w-0 grid-cols-[28px_minmax(0,1fr)] gap-x-4">
      <div
        aria-hidden="true"
        className="grid size-7 place-items-center rounded-full border border-foreground/25 text-[13px] text-foreground tabular-nums"
      >
        {number}
      </div>
      <div className="min-w-0">
        <h2 className="mb-3 font-semibold text-[15px] text-foreground leading-7">{title}</h2>
        {children}
      </div>
    </section>
  );
}

function InstructionsView({
  instructions,
  programId,
}: {
  instructions: ProgramInstructions;
  programId: ConnectProgramId;
}) {
  switch (instructions.kind) {
    case "command":
      return <CodeBox value={instructions.command} copyLabel={t("settings.connect.copyCommand")} />;
    case "config":
      return (
        <div className="grid gap-3">
          <p className="text-muted-foreground">
            <code className="block font-mono text-[13px] text-foreground">
              {instructions.filePath}
            </code>
            {programId === "antigravity" && t("settings.connect.antigravityOpen")}
          </p>
          <CodeBox value={instructions.config} copyLabel={t("settings.connect.copyConfig")} />
        </div>
      );
    case "config_and_command":
      return (
        <div className="grid gap-3">
          <p className="text-muted-foreground">
            <code className="block font-mono text-[13px] text-foreground">
              {instructions.filePath}
            </code>
            {t("settings.connect.opencodeNote")}
          </p>
          <CodeBox value={instructions.config} copyLabel={t("settings.connect.copyConfig")} />
          <p className="text-muted-foreground">{t("settings.connect.opencodeAuthHint")}</p>
          <CodeBox value={instructions.command} copyLabel={t("settings.connect.copyCommand")} />
        </div>
      );
    case "url":
      return (
        <div className="grid gap-3">
          <CodeBox value={instructions.url} copyLabel={t("settings.connect.copyUrl")} />
          <p className="text-muted-foreground">
            {t("settings.connect.otherHint")}{" "}
            <Link
              to="/settings/api-keys"
              className="rounded-sm text-foreground underline underline-offset-4 outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              {t("settings.connect.otherApiKeys")}
            </Link>
            .
          </p>
        </div>
      );
  }
}

function CodeBox({ value, copyLabel }: { value: string; copyLabel: string }) {
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<number | undefined>(undefined);

  useEffect(() => {
    return () => {
      if (timerRef.current !== undefined) window.clearTimeout(timerRef.current);
    };
  }, []);

  const onCopy = async () => {
    const ok = await copyText(value);
    if (!ok) return;
    setCopied(true);
    if (timerRef.current !== undefined) window.clearTimeout(timerRef.current);
    timerRef.current = window.setTimeout(() => setCopied(false), 1_500);
  };

  const tall = value.split("\n").length > 2;

  return (
    <div
      className={cn(
        "flex min-w-0 justify-between gap-3 rounded-[9px] border bg-muted/40 px-3.5 py-3 dark:bg-black/30",
        tall ? "items-start" : "items-center",
      )}
    >
      <pre className="min-w-0 flex-1 whitespace-pre-wrap break-all font-mono text-[13.5px] text-foreground leading-6 sm:overflow-x-auto sm:whitespace-pre sm:break-normal">
        {value}
      </pre>
      <button
        type="button"
        aria-label={copied ? t("settings.copied") : copyLabel}
        title={copied ? t("settings.copied") : copyLabel}
        onClick={() => void onCopy()}
        className="grid size-8 shrink-0 place-items-center rounded-md text-muted-foreground outline-none transition-colors hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
      >
        {copied ? (
          <Check aria-hidden="true" className="size-4 text-[var(--tag-green)]" />
        ) : (
          <Copy aria-hidden="true" className="size-4" />
        )}
      </button>
    </div>
  );
}

function StatusLine({
  state,
  stopped,
  programId,
  programName,
  connectedProgramsHref,
  onCheckAgain,
}: {
  state: "waiting" | "allowed" | "connected";
  stopped: boolean;
  programId: ConnectProgramId;
  programName: string;
  connectedProgramsHref?: string;
  onCheckAgain: () => void;
}) {
  if (state === "connected") {
    return (
      <div role="status" className="flex min-h-7 flex-wrap items-center gap-x-2 gap-y-1">
        <span
          aria-hidden="true"
          className="size-[7px] shrink-0 rounded-full bg-[var(--tag-green)]"
        />
        <span className="text-foreground">
          {programId === "other"
            ? t("settings.connect.connectedOther")
            : t("settings.connect.connected", { program: programName })}
        </span>
        {connectedProgramsHref && (
          <a
            href={connectedProgramsHref}
            className="rounded-sm text-foreground underline underline-offset-4 outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            {t("settings.connect.connectedPrograms")}
          </a>
        )}
      </div>
    );
  }

  if (stopped) {
    return (
      <div role="status" className="flex min-h-7 flex-wrap items-center gap-x-3 gap-y-2">
        <span className="flex items-center gap-2 text-muted-foreground">
          <span
            aria-hidden="true"
            className="size-[7px] shrink-0 rounded-full bg-muted-foreground/60"
          />
          {state === "allowed"
            ? t("settings.connect.stoppedAllowed")
            : programId === "other"
              ? t("settings.connect.stoppedOther")
              : t("settings.connect.stopped", { program: programName })}
        </span>
        <Button type="button" variant="outline" size="sm" onClick={onCheckAgain}>
          {t("settings.connect.checkAgain")}
        </Button>
      </div>
    );
  }

  return (
    <div role="status" className="flex min-h-7 items-center gap-2 text-muted-foreground">
      <span aria-hidden="true" className="size-[7px] shrink-0 rounded-full bg-[var(--tag-amber)]" />
      <span>
        {state === "allowed"
          ? t("settings.connect.allowed")
          : programId === "other"
            ? t("settings.connect.waitingOther")
            : t("settings.connect.waiting", { program: programName })}
      </span>
    </div>
  );
}
