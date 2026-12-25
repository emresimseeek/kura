import { LogOut, Trash2 } from "lucide-react";
import { useState } from "react";
import { useEndUserSession, useRevokeUserKey, useUserKeys, useUserSessions } from "@/api/admin";
import type { AdminUser } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { IconButton } from "@/components/icon-button";
import { Section } from "@/components/layout";
import { RelativeTime } from "@/components/relative-time";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { deviceName } from "@/lib/device";
import { formatDateTime } from "@/lib/format";
import { personName } from "@/lib/person";
import { KeyExpiry, origin } from "../components/key-parts";
import { Loaded, Rows, RowText } from "../components/layout";
import { RowsSkeleton } from "../skeletons";

/** Sessions and API keys of one account, for an administrator. */
export function UserAccess({ user }: { user: AdminUser }) {
  const sessions = useUserSessions(user.id);
  const keys = useUserKeys(user.id);
  const end = useEndUserSession(user.id);
  const revoke = useRevokeUserKey(user.id);
  // One question at a time: what to remove and how.
  const [asking, setAsking] = useState<{
    label: string;
    action?: string;
    run: () => Promise<unknown>;
  } | null>(null);

  return (
    <>
      <Section
        title={t("settings.security.sessions")}
        actions={
          (sessions.data?.length ?? 0) > 0 && (
            <Button
              variant="outline"
              size="sm"
              onClick={() =>
                setAsking({
                  label: t("settings.users.endAll"),
                  run: () => end.mutateAsync(null),
                })
              }
            >
              {t("settings.users.endAll")}
            </Button>
          )
        }
      >
        <Loaded query={sessions} skeleton={<RowsSkeleton two rows={2} icons={1} />}>
          {(data) => (
            <Rows
              items={data}
              rowKey={(session) => session.id}
              empty={{ title: t("settings.users.noSessions") }}
            >
              {(session) => (
                <>
                  <RowText
                    title={deviceName(session.user_agent) || t("settings.security.unknownDevice")}
                    meta={`${session.ip} · ${formatDateTime(session.last_seen_at)}`}
                  />
                  <IconButton
                    edge="end"
                    className="text-muted-foreground"
                    label={t("settings.security.endSessionOf", {
                      name: deviceName(session.user_agent) || t("settings.security.unknownDevice"),
                    })}
                    onClick={() =>
                      setAsking({
                        label: t("settings.security.endSession"),
                        run: () => end.mutateAsync(session.id),
                      })
                    }
                  >
                    <LogOut aria-hidden="true" />
                  </IconButton>
                </>
              )}
            </Rows>
          )}
        </Loaded>
      </Section>
      <Section title={t("settings.page.apiKeys")}>
        <Loaded query={keys} skeleton={<RowsSkeleton two rows={2} icons={1} />}>
          {(data) => (
            <Rows items={data} rowKey={(key) => key.id} empty={{ title: t("settings.keys.empty") }}>
              {(key) => (
                <>
                  <RowText
                    title={key.name}
                    meta={
                      <>
                        <code>{key.prefix}…</code>
                        {" · "}
                        {key.scopes.map((scope) => t(`settings.keys.scope.${scope}`)).join(", ")}
                        {" · "}
                        {t(key.limited ? "settings.members.limit" : "settings.keys.allProjects")}
                        <br />
                        {key.last_used_at === null ? (
                          t("keys.notUsed")
                        ) : (
                          <>
                            {t("keys.lastUse")}: <RelativeTime value={key.last_used_at} />
                            {key.last_used_ip &&
                              ` · ${origin(key.last_used_client, key.last_used_ip)}`}
                          </>
                        )}
                      </>
                    }
                  />
                  {key.expires_at !== null && (
                    <span className="shrink-0 text-xs">
                      <KeyExpiry apiKey={key} />
                    </span>
                  )}
                  <IconButton
                    edge="end"
                    className="text-muted-foreground"
                    label={t("settings.keys.revokeItem", { name: key.name })}
                    onClick={() =>
                      setAsking({
                        label: t("settings.keys.revokeTitle", { name: key.name }),
                        action: t("settings.revoke"),
                        run: () => revoke.mutateAsync(key.id),
                      })
                    }
                  >
                    <Trash2 aria-hidden="true" />
                  </IconButton>
                </>
              )}
            </Rows>
          )}
        </Loaded>
      </Section>
      <ConfirmDialog
        open={asking !== null}
        onOpenChange={() => setAsking(null)}
        title={asking?.label ?? ""}
        description={personName(user)}
        confirmLabel={asking?.action ?? asking?.label ?? ""}
        onConfirm={() => asking?.run()}
      />
    </>
  );
}
