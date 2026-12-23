import { LogOut } from "lucide-react";
import { useState } from "react";
import {
  useAccount,
  useChangePassword,
  useEndSession,
  useSessions,
  useUnlinkProvider,
} from "@/api/account";
import { ApiError, apiUrl } from "@/api/client";
import { useInstance, useProviderName, useProviderText } from "@/api/instance";
import type { ErrorCode, Provider, Session } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { Section } from "@/components/layout";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { useKept } from "@/hooks/use-kept";
import { t } from "@/i18n";
import { deviceName } from "@/lib/device";
import { formatDateTime, formatRelative } from "@/lib/format";
import { Form } from "../components/form";
import { Loaded, Row, RowText, rowsClass } from "../components/layout";
import { TwoFactor } from "../components/two-factor";
import { SettingsPage } from "../settings-page";
import { RowsSkeleton } from "../skeletons";

export default function SecurityRoute() {
  return (
    <SettingsPage title={t("settings.page.security")}>
      <Password />
      <TwoFactor />
      <Providers />
      <Sessions />
    </SettingsPage>
  );
}

function Password() {
  const account = useAccount();
  const change = useChangePassword();
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const label = account.has_password
    ? t("settings.security.changePassword")
    : t("settings.security.setPassword");

  return (
    <Section title={t("settings.security.password")}>
      <Form
        inline
        onSubmit={async (shown) => {
          // A password manager can fill a field without an event. What is seen counts.
          const read = (name: string) => String(shown.get(name) ?? "");
          await change.mutateAsync({ current: read("current") || undefined, next: read("next") });
          setCurrent("");
          setNext("");
        }}
        submitLabel={label}
        pending={change.isPending}
        error={change.error}
      >
        {account.has_password && (
          <TextField
            label={t("settings.security.current")}
            name="current"
            type="password"
            autoComplete="current-password"
            required
            value={current}
            onChange={(event) => setCurrent(event.target.value)}
          />
        )}
        <TextField
          label={t("auth.newPassword")}
          name="next"
          type="password"
          autoComplete="new-password"
          description={t("auth.passwordHint")}
          required
          minLength={10}
          value={next}
          onChange={(event) => setNext(event.target.value)}
        />
        {change.isSuccess && <p role="status">{t("settings.security.passwordSaved")}</p>}
      </Form>
    </Section>
  );
}

const isClosed = (_: Provider | null, next: Provider | null) => next === null;

function Providers() {
  const account = useAccount();
  const offered = useInstance().data?.providers ?? [];
  const unlink = useUnlinkProvider();
  const nameOf = useProviderName();
  const textOf = useProviderText();
  const [removing, setRemoving] = useState<Provider | null>(null);
  // While the dialog fades out it still says what it said.
  const asked = useKept(removing, isClosed) ?? "oidc";
  // Set by the server when it sends the browser back from a provider.
  const [result] = useState(() => new URLSearchParams(window.location.search));
  const shown = [...new Set([...offered, ...account.providers])];
  if (shown.length === 0) return null;
  const linked = result.get("linked") as Provider | null;
  const failure = result.get("error");

  return (
    <Section title={t("settings.security.providers")}>
      {linked && account.providers.includes(linked) && (
        <p role="status">{t("settings.security.linked", { name: nameOf(linked) })}</p>
      )}
      <FormError
        error={failure ? new ApiError(400, failure as ErrorCode, "") : null}
        messages={{
          oauth_unreachable: t("settings.security.unreachable", { name: nameOf("oidc") }),
        }}
      />
      <ul className={rowsClass}>
        {shown.map((provider) => (
          <Row key={provider}>
            <RowText title={<span title={nameOf(provider)}>{nameOf(provider)}</span>} />
            {account.providers.includes(provider) ? (
              <Button
                variant="outline"
                size="sm"
                aria-label={textOf("settings.security.unlink", provider)}
                onClick={() => setRemoving(provider)}
              >
                {t("settings.security.unlinkShort")}
              </Button>
            ) : (
              <Button variant="outline" size="sm" asChild>
                <a
                  href={apiUrl(`/auth/oauth/${provider}`)}
                  aria-label={textOf("settings.security.link", provider)}
                >
                  {t("settings.security.linkShort")}
                </a>
              </Button>
            )}
          </Row>
        ))}
      </ul>
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={() => setRemoving(null)}
        title={textOf("settings.security.unlink", asked)}
        description={textOf("settings.security.unlinkHint", asked)}
        confirmLabel={t("settings.security.unlinkShort")}
        onConfirm={() => unlink.mutateAsync(removing ?? "")}
      />
    </Section>
  );
}

const device = (session: Session) =>
  deviceName(session.user_agent) || t("settings.security.unknownDevice");

function Sessions() {
  const sessions = useSessions();
  const end = useEndSession();
  /** A session, or "others" for all but this one. */
  const [ending, setEnding] = useState<Session | "others" | null>(null);
  const label =
    ending === "others" ? t("settings.security.endOthers") : t("settings.security.endSession");

  return (
    <Section
      title={t("settings.security.sessions")}
      actions={
        (sessions.data?.length ?? 0) > 1 && (
          <Button variant="outline" size="sm" onClick={() => setEnding("others")}>
            {t("settings.security.endOthers")}
          </Button>
        )
      }
    >
      <Loaded query={sessions} skeleton={<RowsSkeleton two rows={2} icons={1} />}>
        {(data) => (
          <ul className={rowsClass}>
            {data.map((session) => (
              <Row key={session.id}>
                <RowText
                  title={device(session)}
                  meta={
                    <>
                      {session.ip}
                      {" · "}
                      <span title={formatDateTime(session.last_seen_at)}>
                        {t("settings.security.lastSeen", {
                          time: formatRelative(session.last_seen_at),
                        })}
                      </span>
                    </>
                  }
                />
                {session.current ? (
                  <span className="text-muted-foreground">
                    {t("settings.security.thisSession")}
                  </span>
                ) : (
                  <IconButton
                    edge="end"
                    className="text-muted-foreground"
                    label={t("settings.security.endSessionOf", { name: device(session) })}
                    onClick={() => setEnding(session)}
                  >
                    <LogOut aria-hidden="true" />
                  </IconButton>
                )}
              </Row>
            ))}
          </ul>
        )}
      </Loaded>
      <ConfirmDialog
        open={ending !== null}
        onOpenChange={() => setEnding(null)}
        title={label}
        description={t("settings.security.endSessionHint")}
        confirmLabel={label}
        onConfirm={() => end.mutateAsync(ending === "others" ? null : (ending?.id ?? null))}
      />
    </Section>
  );
}
