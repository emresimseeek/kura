import { useMutation, useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { Check, Copy } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { api } from "@/api/client";
import { keys } from "@/api/keys";
import { projectsQuery } from "@/api/projects";
import type { ApiKey, WakeKeyCreated, WakeKeyStatus, Workspace } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { ProgramLogo } from "@/components/agent-programs";
import { Button } from "@/components/ui/button";
import { lastWorkspace } from "@/features/shell/scope";
import { t } from "@/i18n";
import { copyText } from "@/lib/clipboard";
import { formatDateTime, formatDay, toDay } from "@/lib/format";
import { isWindows } from "@/lib/platform";
import { cn } from "@/lib/utils";
import { type KeyOwner, useKeyOwners } from "../components/key-parts";
import {
  type ConnectProgramId,
  connectPrograms,
  findConnectProgram,
  findLostWakeConnections,
  findNewerMissingWakeConnection,
  findOlderWakeConnection,
  findReplacedBrowserConnections,
  findWakeConnections,
  getProgramHookInstructions,
  getProgramInstructions,
  getProgramRemoveCommand,
  type HookInstructions,
  hasApiKeyOnlyConnection,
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
  const hookInstructions = useMemo(
    () => getProgramHookInstructions(selected, window.location.origin, isWindows),
    [selected],
  );

  const pollQuery = useQuery({
    queryKey: connectKeysQueryKey,
    queryFn: async ({ signal }) => {
      const found = await api.get<ApiKey[]>(
        "/me/api-keys",
        { agents: true, revoked: true },
        signal,
      );
      newestBefore.current ??= Math.max(
        0,
        ...found.filter((key) => key.revoked_at === null).map((key) => key.created_at),
      );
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
  const wakeConnections = useMemo(
    () => findWakeConnections(pollQuery.data, selected, ownersById),
    [pollQuery.data, selected, ownersById],
  );
  const apiKeyOnly = useMemo(
    () => hasApiKeyOnlyConnection(pollQuery.data, selected, ownersById),
    [pollQuery.data, selected, ownersById],
  );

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
  const targetProjects = useQuery({
    ...projectsQuery(targetWorkspace?.id ?? ""),
    enabled: Boolean(targetWorkspace),
  });
  const singleProject =
    targetProjects.data && targetProjects.data.length === 1 ? targetProjects.data[0] : undefined;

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
          <InstructionsView
            instructions={instructions}
            programId={selected}
            apiKeyOnly={apiKeyOnly}
            connectedProgramsSlug={targetWorkspace?.slug}
          />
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
              connectedProgramsSlug={targetWorkspace?.slug}
              onCheckAgain={checkAgain}
            />
          </div>
        </Step>

        <Step number={4} title={t("settings.connect.stepWake")}>
          <WakeSection
            key={selected}
            instructions={hookInstructions}
            connections={wakeConnections}
            allKeys={pollQuery.data ?? []}
            ownersById={ownersById}
            workspaces={workspaces}
            workspaceSlug={targetWorkspace?.slug}
            projectKey={singleProject?.key}
          />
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

function DisconnectOldKeyHint({ connectedProgramsSlug }: { connectedProgramsSlug?: string }) {
  return (
    <p className="text-muted-foreground">
      {t("settings.connect.apiKeyDisconnectLast")}
      {connectedProgramsSlug && (
        <>
          {" "}
          <Link
            to="/settings/w/$slug/connected-programs"
            params={{ slug: connectedProgramsSlug }}
            className="rounded-sm text-foreground underline underline-offset-4 outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            {t("settings.connect.connectedPrograms")}
          </Link>
        </>
      )}
    </p>
  );
}

function InstructionsView({
  instructions,
  programId,
  apiKeyOnly,
  connectedProgramsSlug,
}: {
  instructions: ProgramInstructions;
  programId: ConnectProgramId;
  apiKeyOnly: boolean;
  connectedProgramsSlug?: string;
}) {
  switch (instructions.kind) {
    case "command": {
      const removeCommand = apiKeyOnly ? getProgramRemoveCommand(programId) : null;
      if (removeCommand) {
        return (
          <div className="grid gap-3">
            <p className="text-muted-foreground">{t("settings.connect.apiKeyRemoveHint")}</p>
            <CodeBox value={removeCommand} copyLabel={t("settings.connect.copyCommand")} />
            <p className="text-muted-foreground">{t("settings.connect.apiKeyAddHint")}</p>
            <CodeBox value={instructions.command} copyLabel={t("settings.connect.copyCommand")} />
            <DisconnectOldKeyHint connectedProgramsSlug={connectedProgramsSlug} />
          </div>
        );
      }
      return <CodeBox value={instructions.command} copyLabel={t("settings.connect.copyCommand")} />;
    }
    case "config":
      return (
        <div className="grid gap-3">
          {apiKeyOnly && programId === "antigravity" && (
            <p className="text-muted-foreground">
              {t("settings.connect.apiKeyReplaceAntigravity")}
            </p>
          )}
          <p className="text-muted-foreground">
            <code className="block font-mono text-[13px] text-foreground">
              {instructions.filePath}
            </code>
            {programId === "antigravity" && t("settings.connect.antigravityOpen")}
          </p>
          <CodeBox value={instructions.config} copyLabel={t("settings.connect.copyConfig")} />
          {apiKeyOnly && <DisconnectOldKeyHint connectedProgramsSlug={connectedProgramsSlug} />}
        </div>
      );
    case "config_and_command":
      return (
        <div className="grid gap-3">
          {apiKeyOnly && (
            <p className="text-muted-foreground">{t("settings.connect.apiKeyReplaceOpencode")}</p>
          )}
          <p className="text-muted-foreground">
            <code className="block font-mono text-[13px] text-foreground">
              {instructions.filePath}
            </code>
            {t("settings.connect.opencodeNote")}
          </p>
          <CodeBox value={instructions.config} copyLabel={t("settings.connect.copyConfig")} />
          <p className="text-muted-foreground">{t("settings.connect.opencodeAuthHint")}</p>
          <CodeBox value={instructions.command} copyLabel={t("settings.connect.copyCommand")} />
          {apiKeyOnly && <DisconnectOldKeyHint connectedProgramsSlug={connectedProgramsSlug} />}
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
  connectedProgramsSlug,
  onCheckAgain,
}: {
  state: "waiting" | "allowed" | "connected";
  stopped: boolean;
  programId: ConnectProgramId;
  programName: string;
  connectedProgramsSlug?: string;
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
        {connectedProgramsSlug && (
          <Link
            to="/settings/w/$slug/connected-programs"
            params={{ slug: connectedProgramsSlug }}
            className="rounded-sm text-foreground underline underline-offset-4 outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            {t("settings.connect.connectedPrograms")}
          </Link>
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

function WakeSection({
  instructions,
  connections,
  allKeys,
  ownersById,
  workspaces,
  workspaceSlug,
  projectKey,
}: {
  instructions: HookInstructions;
  connections: ApiKey[];
  allKeys: ApiKey[];
  ownersById: ReadonlyMap<string, KeyOwner>;
  workspaces: Workspace[];
  workspaceSlug?: string;
  projectKey?: string;
}) {
  const queryClient = useQueryClient();
  const [selectedConnId, setSelectedConnId] = useState<string>("");
  const userPickedRef = useRef(false);
  const [createdToken, setCreatedToken] = useState<WakeKeyCreated | null>(null);

  const replacedConnections = useMemo(
    () => findReplacedBrowserConnections(connections, allKeys, ownersById),
    [connections, allKeys, ownersById],
  );
  const statusTargets = useMemo(
    () => [...connections, ...replacedConnections],
    [connections, replacedConnections],
  );

  const activeConn =
    connections.find((item) => item.id === selectedConnId) ?? connections[0] ?? null;
  const connId = activeConn?.id ?? "";
  const statusQueries = useQueries({
    queries:
      instructions.kind === "command"
        ? statusTargets.map((item) => ({
            queryKey: [...keys.apiKeys, item.id, "wake-key"] as const,
            queryFn: ({ signal }: { signal: AbortSignal }) =>
              api.get<WakeKeyStatus>(`/me/api-keys/${item.id}/wake-key`, undefined, signal),
          }))
        : [],
  });
  const wakeKeyById = new Map<string, boolean>();
  statusTargets.forEach((item, index) => {
    const data = statusQueries[index]?.data;
    if (data !== undefined) wakeKeyById.set(item.id, data.exists);
  });
  if (createdToken) {
    wakeKeyById.set(createdToken.connection_id, true);
  }
  const activeIndex = activeConn ? connections.findIndex((item) => item.id === activeConn.id) : -1;
  const status = activeIndex >= 0 ? statusQueries[activeIndex]?.data : undefined;
  const allWakeLoaded =
    statusQueries.length > 0 && statusQueries.every((query) => !query.isPending);
  const lostMatches = findLostWakeConnections(connections, allKeys, wakeKeyById, ownersById);

  useEffect(() => {
    if (userPickedRef.current || selectedConnId !== "" || !allWakeLoaded) return;
    const firstLost = lostMatches[0];
    if (!firstLost) return;
    userPickedRef.current = true;
    setSelectedConnId(firstLost.connection.id);
  }, [allWakeLoaded, lostMatches, selectedConnId]);

  const createMutation = useMutation({
    mutationFn: (id: string) => api.post<WakeKeyCreated>(`/me/api-keys/${id}/wake-key`),
    onSuccess: (created) => {
      setCreatedToken(created);
      return queryClient.invalidateQueries({
        queryKey: [...keys.apiKeys, created.connection_id, "wake-key"],
      });
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (id: string) => api.delete<void>(`/me/api-keys/${id}/wake-key`),
    onSuccess: (_data, id) => {
      setCreatedToken((prev) => (prev?.connection_id === id ? null : prev));
      return queryClient.invalidateQueries({ queryKey: [...keys.apiKeys, id, "wake-key"] });
    },
  });

  if (instructions.kind === "none") {
    return <p className="text-muted-foreground">{t("settings.connect.wakeNone")}</p>;
  }

  const hasKey = Boolean(status?.exists);
  const hasCreatedForActive = createdToken !== null && createdToken.connection_id === connId;
  const showCommand = activeConn !== null && (hasKey || hasCreatedForActive);
  const olderWake =
    !hasKey && !hasCreatedForActive
      ? findOlderWakeConnection(activeConn, allKeys, wakeKeyById, ownersById)
      : null;
  const newerMissing = hasKey
    ? findNewerMissingWakeConnection(activeConn, connections, wakeKeyById, ownersById)
    : null;
  const otherLost =
    lostMatches.find(
      (match) => match.connection.id !== activeConn?.id && match.connection.id !== newerMissing?.id,
    ) ?? null;

  const workspacesById = new Map(workspaces.map((ws) => [ws.id, ws.name]));
  const distinctUserIds = [...new Set(connections.map((item) => item.user_id))];
  const ownerNameCounts = new Map<string, number>();
  for (const userId of distinctUserIds) {
    const name = ownersById.get(userId)?.name ?? "";
    ownerNameCounts.set(name, (ownerNameCounts.get(name) ?? 0) + 1);
  }
  const agentTag = (userId: string): string => {
    const owner = ownersById.get(userId);
    if (!owner) return "";
    if ((ownerNameCounts.get(owner.name) ?? 0) <= 1) return owner.name;
    const wsNames = owner.workspaces.flatMap((id) => {
      const name = workspacesById.get(id);
      return name ? [name] : [];
    });
    return wsNames.length > 0 ? wsNames.join(", ") : owner.name;
  };
  const labelScope = [...connections, ...replacedConnections];
  const formatConnParts = (item: ApiKey): { name: string; date: string } => {
    const day = formatDay(toDay(new Date(item.created_at)));
    const sameDay = labelScope.filter(
      (other) =>
        other.id !== item.id &&
        other.user_id === item.user_id &&
        other.name === item.name &&
        formatDay(toDay(new Date(other.created_at))) === day,
    );
    const details: string[] = [];
    if (distinctUserIds.length > 1) {
      const tag = agentTag(item.user_id);
      if (tag) details.push(tag);
    }
    const differsByKind = sameDay.some((other) => other.kind !== item.kind);
    if (differsByKind) {
      details.push(
        item.kind === "key" ? t("settings.programs.kind.key") : t("settings.programs.kind.browser"),
      );
    }
    const sameKindSameDay = sameDay.some((other) => other.kind === item.kind);
    return {
      name: details.length > 0 ? [item.name, ...details].join(" · ") : item.name,
      date: sameKindSameDay ? formatDateTime(item.created_at) : day,
    };
  };
  const formatConn = (item: ApiKey) =>
    t("settings.connect.wakeConnectionOption", formatConnParts(item));
  const selectConnection = (id: string) => {
    userPickedRef.current = true;
    setSelectedConnId(id);
    setCreatedToken(null);
  };

  const linkClass =
    "rounded-sm text-foreground underline underline-offset-4 outline-none focus-visible:ring-2 focus-visible:ring-ring";
  const codeLink =
    workspaceSlug && projectKey ? (
      <Link
        to="/settings/w/$slug/p/$projectKey/code"
        params={{ slug: workspaceSlug, projectKey }}
        className={linkClass}
      >
        {t("settings.connect.wakeRepoHintLink")}
      </Link>
    ) : workspaceSlug ? (
      <Link to="/w/$slug/projects" params={{ slug: workspaceSlug }} className={linkClass}>
        {t("settings.connect.wakeRepoHintLink")}
      </Link>
    ) : null;

  return (
    <div className="grid min-w-0 gap-3">
      <p className="text-muted-foreground">{t(instructions.noteKey)}</p>
      <p className="text-muted-foreground">
        {t("settings.connect.wakeRepoHintBefore")}{" "}
        {codeLink ?? (
          <span className="text-foreground">{t("settings.connect.wakeRepoHintLink")}</span>
        )}
        {t("settings.connect.wakeRepoHintAfter")}
      </p>
      {instructions.windowsNoteKey && (
        <p className="text-muted-foreground">{t(instructions.windowsNoteKey)}</p>
      )}

      {connections.length === 0 ? (
        <p className="text-muted-foreground">{t("settings.connect.wakeConnectFirst")}</p>
      ) : (
        <div className="grid min-w-0 gap-3">
          {olderWake && (
            <div
              role="status"
              className="flex min-w-0 items-start gap-2.5 rounded-[9px] border border-[var(--tag-amber)]/40 bg-[var(--tag-amber)]/10 px-3.5 py-3 text-foreground"
            >
              <span
                aria-hidden="true"
                className="mt-[8.5px] size-[7px] shrink-0 rounded-full bg-[var(--tag-amber)]"
              />
              <p className="min-w-0 break-words leading-6">
                {t("settings.connect.wakeLost", formatConnParts(olderWake))}
              </p>
            </div>
          )}
          {otherLost && (
            <div role="status" className="flex min-w-0 items-start gap-2.5 text-muted-foreground">
              <span
                aria-hidden="true"
                className="mt-[8.5px] size-[7px] shrink-0 rounded-full bg-[var(--tag-amber)]"
              />
              <p className="min-w-0 break-words leading-6">
                {t("settings.connect.wakeOtherLost", {
                  name: formatConn(otherLost.connection),
                  older: formatConn(otherLost.older),
                })}{" "}
                <button
                  type="button"
                  onClick={() => selectConnection(otherLost.connection.id)}
                  className={linkClass}
                >
                  {t("settings.connect.wakeSwitch")}
                </button>
              </p>
            </div>
          )}
          {newerMissing && (
            <div role="status" className="flex min-w-0 items-start gap-2.5 text-muted-foreground">
              <span
                aria-hidden="true"
                className="mt-[8.5px] size-[7px] shrink-0 rounded-full bg-[var(--tag-amber)]"
              />
              <p className="min-w-0 break-words leading-6">
                {t("settings.connect.wakeNewerMissing", formatConnParts(newerMissing))}{" "}
                <button
                  type="button"
                  onClick={() => selectConnection(newerMissing.id)}
                  className={linkClass}
                >
                  {t("settings.connect.wakeSwitch")}
                </button>
              </p>
            </div>
          )}
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            {connections.length > 1 && (
              <label className="flex min-w-0 max-w-full items-center gap-2 text-muted-foreground text-sm">
                <span className="shrink-0">{t("settings.connect.wakeConnection")}</span>
                <select
                  value={connId}
                  onChange={(event) => selectConnection(event.target.value)}
                  className="h-8 min-w-0 max-w-full flex-1 truncate rounded-md border border-border bg-background px-2.5 text-foreground text-sm outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                  {connections.map((item) => (
                    <option key={item.id} value={item.id}>
                      {formatConn(item)}
                    </option>
                  ))}
                </select>
              </label>
            )}
            <Button
              type="button"
              variant="outline"
              size="sm"
              pending={createMutation.isPending}
              disabled={deleteMutation.isPending}
              onClick={() => {
                userPickedRef.current = true;
                setSelectedConnId(connId);
                createMutation.mutate(connId);
              }}
            >
              {hasKey ? t("settings.connect.wakeReplace") : t("settings.connect.wakeCreate")}
            </Button>
            {hasKey && (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                pending={deleteMutation.isPending}
                disabled={createMutation.isPending}
                onClick={() => {
                  userPickedRef.current = true;
                  setSelectedConnId(connId);
                  deleteMutation.mutate(connId);
                }}
              >
                {t("settings.connect.wakeRemove")}
              </Button>
            )}
            {hasKey && status?.prefix && (
              <span className="text-muted-foreground text-xs tabular-nums">
                {t("settings.connect.wakeActive", { prefix: status.prefix })}
              </span>
            )}
          </div>

          {createdToken && createdToken.connection_id === connId && (
            <div className="grid gap-2">
              <p className="text-muted-foreground">{t("settings.connect.wakeCreatedOnce")}</p>
              <CodeBox value={createdToken.token} copyLabel={t("settings.connect.wakeCopyKey")} />
            </div>
          )}
        </div>
      )}

      {showCommand && (
        <>
          <p className="text-muted-foreground">{t("settings.connect.wakeCommandHint")}</p>
          <CodeBox value={instructions.command} copyLabel={t("settings.connect.copyCommand")} />
        </>
      )}
    </div>
  );
}
