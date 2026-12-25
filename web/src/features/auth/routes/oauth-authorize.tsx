import { useQuery } from "@tanstack/react-query";
import { Link, useLocation } from "@tanstack/react-router";
import { Plug } from "lucide-react";
import { type ReactNode, useEffect, useId, useRef, useState } from "react";
import { useAccount } from "@/api/account";
import { api } from "@/api/client";
import { useInstance } from "@/api/instance";
import type { ApiKeyScope, OAuthDecisionResult, OAuthRequest } from "@/api/types";
import { findAgentProgram, ProgramLogo } from "@/components/agent-programs";
import { ScrollArea } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { t } from "@/i18n";
import { errorMessage } from "@/lib/errors";
import { linkClass } from "../shell";

type AccessLevel = "read" | "write" | "delete";

const allWorkspacesValue = "__all__";
const blockedProtocols = new Set(["javascript:", "data:", "vbscript:", "blob:", "file:", "about:"]);

function isSafeRedirectTarget(url: string): boolean {
  try {
    const parsed = new URL(url);
    return !blockedProtocols.has(parsed.protocol.toLowerCase());
  } catch {
    return false;
  }
}

/** What is chosen first. A program that asks for deleting does not get it before the person chooses it. */
function initialAccess(scopes: readonly ApiKeyScope[]): AccessLevel {
  if (scopes.includes("write") || scopes.includes("delete")) return "write";
  return "read";
}

function scopesForAccess(access: AccessLevel): ApiKeyScope[] {
  if (access === "delete") return ["read", "write", "delete"];
  if (access === "write") return ["read", "write"];
  return ["read"];
}

/** OAuth browser consent screen outside the app layout, matching M2. */
export default function OAuthAuthorizeRoute() {
  // Never include the query string in the browser tab title.
  useDocumentTitle(t("auth.oauth.title"));

  const account = useAccount();
  const instance = useInstance().data;
  const appName = instance?.name || "Kura";
  const { searchStr } = useLocation();
  const rawQuery = searchStr.startsWith("?") ? searchStr.slice(1) : searchStr;

  const request = useQuery({
    queryKey: ["oauth-request", rawQuery],
    queryFn: ({ signal }) => api.get<OAuthRequest>(`/oauth/request${searchStr}`, undefined, signal),
    staleTime: 0,
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
  });

  if (request.isPending) {
    return (
      <OAuthCard>
        <div role="status" className="py-6 text-center text-muted-foreground">
          {t("common.loading")}
        </div>
      </OAuthCard>
    );
  }

  if (request.isError || !request.data) {
    return (
      <OAuthCard>
        <div className="grid gap-4 text-center">
          <h1 className="font-semibold text-lg text-foreground tracking-tight">
            {t("auth.oauth.title")}
          </h1>
          <p role="alert" className="text-balance text-muted-foreground">
            {errorMessage(request.error)}
          </p>
          <p>
            <Link to="/" className={linkClass}>
              {t("auth.oauth.backToKura", { app: appName })}
            </Link>
          </p>
        </div>
      </OAuthCard>
    );
  }

  return (
    <OAuthConsentForm
      key={rawQuery}
      data={request.data}
      rawQuery={rawQuery}
      userName={account.name}
      appName={appName}
    />
  );
}

function OAuthConsentForm({
  data,
  rawQuery,
  userName,
  appName,
}: {
  data: OAuthRequest;
  rawQuery: string;
  userName: string;
  appName: string;
}) {
  const computerId = useId();
  const knownProgram = findAgentProgram(data.client.program);
  const displayName = knownProgram?.label ?? data.client.name;
  const noWorkspace = data.workspaces.length === 0;
  const singleWorkspace = data.workspaces.length === 1 ? data.workspaces[0] : undefined;

  const [workspaceId, setWorkspaceId] = useState<string>(allWorkspacesValue);
  const [access, setAccess] = useState<AccessLevel>(() => initialAccess(data.scopes));
  const [computer, setComputer] = useState<string>(data.computer);
  const [submitting, setSubmitting] = useState(false);
  const [done, setDone] = useState(false);
  const [decisionError, setDecisionError] = useState<string | null>(null);
  const lockedRef = useRef(false);

  useEffect(() => {
    setAccess(initialAccess(data.scopes));
    setComputer(data.computer);
    setWorkspaceId(allWorkspacesValue);
  }, [data.scopes, data.computer]);

  const title = knownProgram
    ? t("auth.oauth.connectKnown", { name: displayName, app: appName })
    : t("auth.oauth.connectUnknown", { name: data.client.name, app: appName });

  const subtitle = data.redirect.local
    ? t("auth.oauth.localSubtitle", { user: userName })
    : t("auth.oauth.remoteSubtitle", { host: data.redirect.host, user: userName });

  const decide = async (allow: boolean) => {
    // Synchronous guard prevents double submission before React commits disabled state.
    if (lockedRef.current) return;
    if (allow && noWorkspace) return;
    lockedRef.current = true;
    setSubmitting(true);

    const chosenWorkspace = singleWorkspace
      ? singleWorkspace.id
      : noWorkspace || workspaceId === allWorkspacesValue
        ? null
        : workspaceId;

    try {
      const result = await api.post<OAuthDecisionResult>("/oauth/decision", {
        request: rawQuery,
        allow,
        workspace_id: chosenWorkspace,
        scopes: scopesForAccess(access),
        computer: computer.trim() || data.computer,
      });
      if (!isSafeRedirectTarget(result.redirect_to)) {
        setDecisionError(t("auth.oauth.badRedirect"));
        return;
      }
      setDone(true);
      window.location.assign(result.redirect_to);
    } catch (error) {
      setDecisionError(errorMessage(error));
    }
  };

  if (decisionError !== null) {
    return (
      <OAuthCard>
        <div className="grid gap-4 text-center">
          <h1 className="font-semibold text-lg text-foreground tracking-tight">{title}</h1>
          <p role="alert" className="text-balance text-muted-foreground">
            {decisionError}
          </p>
          <p>
            <Link to="/" className={linkClass}>
              {t("auth.oauth.backToKura", { app: appName })}
            </Link>
          </p>
        </div>
      </OAuthCard>
    );
  }

  if (done) {
    return (
      <OAuthCard>
        <div role="status" className="grid gap-2 py-2 text-center">
          <h1 className="font-semibold text-lg text-foreground tracking-tight">
            {t("auth.oauth.closeTab")}
          </h1>
          <p className="text-muted-foreground">{title}</p>
        </div>
      </OAuthCard>
    );
  }

  return (
    <OAuthCard>
      <div className="mb-6 flex items-center gap-3.5">
        {knownProgram ? (
          <ProgramLogo program={knownProgram.id} className="size-[30px]" />
        ) : (
          <span
            aria-hidden="true"
            className="grid size-[30px] shrink-0 place-items-center rounded-lg border text-muted-foreground"
          >
            <Plug className="size-4" />
          </span>
        )}
        <div className="min-w-0">
          <h1 className="font-semibold text-[18px] text-foreground leading-[26px] tracking-tight">
            {title}
          </h1>
          <p className="text-muted-foreground text-sm leading-5">{subtitle}</p>
        </div>
      </div>

      {!knownProgram && (
        <p role="alert" className="mb-4 text-[var(--tag-amber)] text-sm">
          {t("auth.oauth.unknownNotice", { app: appName })}
        </p>
      )}

      <div className="mb-6 divide-y divide-border border-y border-border">
        <div className="flex min-h-12 items-center justify-between gap-4 py-2">
          <span className="shrink-0 text-muted-foreground">{t("auth.oauth.workspace")}</span>
          {noWorkspace ? (
            <span className="text-right text-foreground text-sm">
              {t("auth.oauth.noWorkspace")}
            </span>
          ) : singleWorkspace ? (
            <span className="min-w-0 truncate text-right text-foreground text-sm">
              {singleWorkspace.name}
            </span>
          ) : (
            <Select value={workspaceId} disabled={submitting} onValueChange={setWorkspaceId}>
              <SelectTrigger
                aria-label={t("auth.oauth.workspace")}
                className="h-auto w-auto max-w-[65%] border-0 bg-transparent px-0 py-0 text-right font-normal text-foreground shadow-none hover:bg-transparent focus-visible:ring-2 dark:bg-transparent dark:hover:bg-transparent"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent position="popper" align="end">
                <SelectItem value={allWorkspacesValue}>{t("auth.oauth.allWorkspaces")}</SelectItem>
                {data.workspaces.map((workspace) => (
                  <SelectItem key={workspace.id} value={workspace.id}>
                    {workspace.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          )}
        </div>

        <div className="flex min-h-12 items-center justify-between gap-4 py-2">
          <span className="shrink-0 text-muted-foreground">{t("auth.oauth.access")}</span>
          <Select
            value={access}
            disabled={submitting}
            onValueChange={(value) => setAccess(value as AccessLevel)}
          >
            <SelectTrigger
              aria-label={t("auth.oauth.access")}
              className="h-auto w-auto max-w-[65%] border-0 bg-transparent px-0 py-0 text-right font-normal text-foreground shadow-none hover:bg-transparent focus-visible:ring-2 dark:bg-transparent dark:hover:bg-transparent"
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent position="popper" align="end">
              <SelectItem value="read">{t("auth.oauth.access.read")}</SelectItem>
              <SelectItem value="write">{t("auth.oauth.access.write")}</SelectItem>
              <SelectItem value="delete">{t("auth.oauth.access.delete")}</SelectItem>
            </SelectContent>
          </Select>
        </div>

        <div className="flex min-h-12 items-center justify-between gap-4 py-2">
          <label htmlFor={computerId} className="shrink-0 text-muted-foreground">
            {t("auth.oauth.computer")}
          </label>
          <Input
            id={computerId}
            value={computer}
            maxLength={60}
            autoComplete="off"
            disabled={submitting}
            onChange={(event) => setComputer(event.target.value)}
            className="h-8 w-44 max-w-[60%] text-right text-sm"
          />
        </div>
        {data.connected.includes(computer.trim() || data.computer) && (
          <p role="status" className="py-3 text-muted-foreground text-sm">
            {t("auth.oauth.computerTaken", { name: computer.trim() || data.computer })}
          </p>
        )}
      </div>

      <div className="grid grid-cols-2 gap-3">
        <Button
          type="button"
          variant="outline"
          disabled={submitting}
          className="h-9 w-full justify-center"
          onClick={() => void decide(false)}
        >
          {t("auth.oauth.cancel")}
        </Button>
        <Button
          type="button"
          variant="default"
          disabled={submitting || noWorkspace}
          className="h-9 w-full justify-center"
          onClick={() => void decide(true)}
        >
          {t("auth.oauth.allow")}
        </Button>
      </div>
    </OAuthCard>
  );
}

function OAuthCard({ children }: { children: ReactNode }) {
  return (
    <main className="flex h-full flex-col bg-background">
      <ScrollArea tabIndex={-1}>
        <div className="m-auto w-full max-w-[472px] p-4 sm:max-w-[488px] sm:p-6">
          <div className="w-full rounded-2xl border bg-card p-6 sm:p-8">{children}</div>
        </div>
      </ScrollArea>
    </main>
  );
}
