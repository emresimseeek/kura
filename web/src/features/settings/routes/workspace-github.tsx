import { Download, ExternalLink, FolderGit2, FolderPlus, Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import { ApiError } from "@/api/client";
import { useGitAccounts, useGitRepoChoices, useRemoveGitAccount } from "@/api/git";
import type { ErrorCode, GitAccount } from "@/api/types";
import { canManageWorkspace } from "@/api/workspaces";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { Actions } from "@/components/layout";
import { RowMenu } from "@/components/row-menu";
import { Button } from "@/components/ui/button";
import { DropdownMenuItem, DropdownMenuSeparator } from "@/components/ui/dropdown-menu";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatDay, formatRelative, toDay } from "@/lib/format";
import { Loaded, Rows, RowText } from "../components/layout";
import { ConnectAccount, type Way } from "../git/connect-account";
import { SettingsPage } from "../settings-page";
import { RowsSkeleton } from "../skeletons";

export default function WorkspaceGithubRoute() {
  const workspace = useWorkspace();
  const manage = canManageWorkspace(workspace);
  const accounts = useGitAccounts(workspace.id, manage);
  const remove = useRemoveGitAccount(workspace.id);
  // Set by the server when GitHub sends the browser back.
  const [result] = useState(() => new URLSearchParams(window.location.search));
  const [failure, setFailure] = useState(() => result.get("error"));
  const [added, setAdded] = useState(() => result.get("account"));
  const [way, setWay] = useState<Way | null>(null);
  const [removing, setRemoving] = useState<GitAccount | null>(null);
  const connect = (next: Way) => {
    setFailure(null);
    setWay(next);
  };

  if (!manage) {
    return (
      <SettingsPage title={t("settings.page.github")} description={t("git.managersOnly")}>
        {null}
      </SettingsPage>
    );
  }
  const news = accounts.data?.find((account) => account.id === added && account.state === "ok");
  return (
    <SettingsPage
      title={t("settings.page.github")}
      howTo="github"
      actions={
        <Button onClick={() => connect("app")}>
          <Plus aria-hidden="true" className="bar-icon" />
          {t("git.connect")}
        </Button>
      }
    >
      <Loaded query={accounts} skeleton={<RowsSkeleton two rows={2} icons={1} />}>
        {(data) => (
          <>
            {(failure || news) && (
              <div>
                <FormError error={failure ? new ApiError(400, failure as ErrorCode, "") : null} />
                {!failure && news && <Connected account={news} />}
              </div>
            )}
            <Rows
              items={data}
              rowKey={(account) => account.id}
              below={(account) => {
                const hasMissing =
                  account.missing_permissions.length > 0 || account.missing_events.length > 0;
                const showLogo =
                  account.kind === "app" &&
                  (account.state === "ok" ||
                    account.state === "pending" ||
                    account.state === "paused");
                if (!hasMissing && !showLogo) return null;
                return (
                  <div className="flex min-w-0 flex-col gap-1.5 pb-3 text-xs">
                    {account.missing_permissions.length > 0 && (
                      <p className="min-w-0 break-words text-[var(--tag-amber)]">
                        {t("git.missingPermissions", {
                          permissions: account.missing_permissions.join(", "),
                        })}
                      </p>
                    )}
                    {account.missing_events.length > 0 && (
                      <p className="min-w-0 break-words text-[var(--tag-amber)]">
                        {t("git.missingEvents", {
                          events: account.missing_events.join(", "),
                        })}
                      </p>
                    )}
                    {showLogo && <AppLogoHint account={account} />}
                  </div>
                );
              }}
              empty={{
                icon: FolderGit2,
                title: t("git.empty"),
                description: t("git.emptyHint"),
                action: (
                  <Button variant="outline" onClick={() => connect("app")}>
                    {t("git.connect")}
                  </Button>
                ),
              }}
            >
              {(account) => (
                <AccountRow
                  account={account}
                  onAgain={() => connect(account.kind)}
                  onRemove={() => setRemoving(account)}
                />
              )}
            </Rows>
          </>
        )}
      </Loaded>
      <ConnectAccount
        way={way}
        onChange={setWay}
        onConnected={(account) => {
          setAdded(account.id);
          setWay(null);
        }}
      />
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={() => setRemoving(null)}
        title={t("git.disconnectAccount", { name: removing?.name ?? "" })}
        description={
          <div className="grid gap-2">
            <p>{t("git.disconnectHint")}</p>
            {removing?.url ? (
              <p>
                {t("git.disconnectApp")}{" "}
                <a
                  href={removing.url}
                  target="_blank"
                  rel="noreferrer"
                  className="rounded-sm underline underline-offset-2 outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                  {t("git.appSettings")}
                </a>
              </p>
            ) : (
              <p>{t("git.disconnectToken")}</p>
            )}
          </div>
        }
        confirmLabel={t("git.disconnect")}
        onConfirm={() => remove.mutateAsync(removing?.id ?? "")}
      />
    </SettingsPage>
  );
}

const githubWeb = "https://github.com";
const githubOwner = /^[A-Za-z0-9][A-Za-z0-9_-]{0,99}$/;

/** Extracts the app slug from a GitHub app URL (https://github.com/apps/<slug>). */
function appSlugOf(appUrl: string | null): string | null {
  if (!appUrl) return null;
  try {
    const parsed = new URL(appUrl);
    if (parsed.origin !== githubWeb) return null;
    const prefix = "/apps/";
    if (!parsed.pathname.startsWith(prefix)) return null;
    const rest = parsed.pathname.slice(prefix.length).replace(/\/+$/, "");
    if (!rest || rest.includes("/")) return null;
    const decoded = decodeURIComponent(rest);
    if (!decoded || decoded === "." || decoded === ".." || decoded.includes("/")) return null;
    return decoded;
  } catch {
    return null;
  }
}

/**
 * Links to the GitHub settings page where an app logo is uploaded under Display information.
 * Because git_accounts does not store owner.type, both personal and organization links are
 * returned unless permissions_url already reveals which account type owns the app.
 */
export function appSettingsLinks(account: GitAccount): {
  personal?: string;
  organization?: string;
} {
  const slug = appSlugOf(account.url);
  const tail = slug ? `/${encodeURIComponent(slug)}` : "";
  const personal = `${githubWeb}/settings/apps${tail}`;
  const organization = githubOwner.test(account.name)
    ? `${githubWeb}/organizations/${encodeURIComponent(account.name)}/settings/apps${tail}`
    : undefined;
  if (account.permissions_url?.startsWith(`${githubWeb}/organizations/`)) {
    return organization ? { organization } : { personal };
  }
  if (account.permissions_url?.startsWith(`${githubWeb}/settings/installations/`)) {
    return { personal };
  }
  return organization ? { personal, organization } : { personal };
}

const hintLinkClass =
  "inline-flex items-center gap-1 rounded-sm text-foreground underline underline-offset-2 outline-none hover:text-foreground/80 focus-visible:ring-2 focus-visible:ring-ring";

function AppLogoHint({ account }: { account: GitAccount }) {
  const links = appSettingsLinks(account);
  const both = links.personal !== undefined && links.organization !== undefined;
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground">
      <span className="flex min-w-0 items-start gap-1.5">
        <img
          src="/icon-512.png"
          alt=""
          className="mt-0.5 size-4 shrink-0 rounded-[3px] ring-1 ring-border/60"
        />
        <span className="min-w-0 break-words">{t("git.logo.hint")}</span>
      </span>
      <span className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
        <a href="/icon-512.png" download="kura-logo.png" className={hintLinkClass}>
          <Download aria-hidden="true" className="size-3.5 shrink-0" />
          {t("git.logo.download")}
        </a>
        {links.personal && (
          <a href={links.personal} target="_blank" rel="noreferrer" className={hintLinkClass}>
            <ExternalLink aria-hidden="true" className="size-3.5 shrink-0" />
            {t(both ? "git.logo.personalSettings" : "git.logo.settings")}
          </a>
        )}
        {links.organization && (
          <a href={links.organization} target="_blank" rel="noreferrer" className={hintLinkClass}>
            <ExternalLink aria-hidden="true" className="size-3.5 shrink-0" />
            {t(both ? "git.logo.organizationSettings" : "git.logo.settings")}
          </a>
        )}
      </span>
    </div>
  );
}

/** Says what the new account can read, and where to go on. */
function Connected({ account }: { account: GitAccount }) {
  const choices = useGitRepoChoices(account.workspace_id, account.id);
  return (
    <p role="status">
      {[
        t("git.connected", { name: account.name }),
        choices.data && t("git.canRead", { count: choices.data.length }),
        t("git.next"),
      ]
        .filter(Boolean)
        .join(" ")}
    </p>
  );
}

/** What is wrong with an account, or undefined. */
function troubleOf({ kind, state }: GitAccount): string | undefined {
  switch (state) {
    case "ok":
      return undefined;
    case "pending":
      return t("git.state.pending");
    case "paused":
      return t("git.state.paused");
    case "expired":
      return t(kind === "token" ? "git.state.expiredToken" : "git.state.expiredApp");
    case "no_access":
      return t(kind === "token" ? "git.state.noAccessToken" : "git.state.noAccess");
  }
}

function factsOf(account: GitAccount): string {
  const { repo_count: count, expires_at: end, last_message_at: last } = account;
  return [
    t(`git.${account.kind}`),
    count > 0 ? t("git.repos", { count }) : t("git.noRepos"),
    account.messages
      ? last === null
        ? t("git.noMessage")
        : t("git.lastMessage", { when: formatRelative(last) })
      : t(account.kind === "app" ? "git.noReach" : "git.noMessages"),
    end !== null && t("git.ends", { date: formatDay(toDay(new Date(end))) }),
  ]
    .filter(Boolean)
    .join(" · ");
}

function AccountRow({
  account,
  onAgain,
  onRemove,
}: {
  account: GitAccount;
  onAgain: () => void;
  onRemove: () => void;
}) {
  const {
    name,
    kind,
    state,
    install_url: install,
    url,
    missing_events: missingEvents,
    missing_permissions: missingPermissions,
    permissions_url: permissionsUrl,
  } = account;
  const trouble = troubleOf(account);
  const disconnect = t("git.disconnectAccount", { name });
  const hasMissing = missingPermissions.length > 0 || missingEvents.length > 0;
  return (
    <>
      <RowText
        title={name}
        meta={
          trouble ? (
            <span className={state === "pending" ? undefined : "text-destructive"}>{trouble}</span>
          ) : (
            factsOf(account)
          )
        }
      />
      <Actions>
        {hasMissing && permissionsUrl && (
          <Button variant="outline" size="sm" asChild>
            <a href={permissionsUrl} target="_blank" rel="noreferrer">
              {t("git.approveOnGitHub")}
            </a>
          </Button>
        )}
        {install && (state === "pending" || state === "no_access") && (
          <Button variant="outline" size="sm" asChild>
            <a href={install}>{t("git.chooseRepos")}</a>
          </Button>
        )}
        {url && state === "paused" && (
          <Button variant="outline" size="sm" asChild>
            <a href={url} target="_blank" rel="noreferrer">
              {t("git.repo.open")}
            </a>
          </Button>
        )}
        {(state === "expired" || (state === "no_access" && kind === "token")) && (
          <Button variant="outline" size="sm" onClick={onAgain}>
            {t("git.repo.again")}
          </Button>
        )}
        {kind === "token" ? (
          <IconButton label={disconnect} className="text-muted-foreground" onClick={onRemove}>
            <Trash2 aria-hidden="true" />
          </IconButton>
        ) : (
          <RowMenu label={t("common.actionsFor", { name })} className="text-muted-foreground">
            {install && (
              <DropdownMenuItem asChild>
                <a href={install}>
                  <FolderPlus aria-hidden="true" />
                  {t("git.chooseRepos")}
                </a>
              </DropdownMenuItem>
            )}
            {url && (
              <DropdownMenuItem asChild>
                <a href={url} target="_blank" rel="noreferrer">
                  <ExternalLink aria-hidden="true" />
                  {t("git.openApp")}
                </a>
              </DropdownMenuItem>
            )}
            <DropdownMenuSeparator />
            <DropdownMenuItem variant="destructive" onSelect={onRemove}>
              <Trash2 aria-hidden="true" />
              {t("git.disconnect")}
            </DropdownMenuItem>
          </RowMenu>
        )}
      </Actions>
    </>
  );
}
