import { AlertTriangle, ChevronDown, ChevronRight } from "lucide-react";
import { type FormEvent, useId, useRef, useState } from "react";
import {
  useAuthProviders,
  useDeleteAuthProvider,
  useSaveAdminSettings,
  useSaveAuthProvider,
} from "@/api/admin";
import type { AuthProvider, Provider } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { FormError } from "@/components/error-state";
import { Section } from "@/components/layout";
import { TextAreaField, TextField } from "@/components/text-field";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { FieldGroup } from "@/components/ui/field";
import { t } from "@/i18n";
import { CheckRow, CopyField } from "../components/form";
import { Facts, Loaded, rowsClass } from "../components/layout";

const providerLabels: Record<Provider, string> = {
  google: "Google",
  github: "GitHub",
  oidc: "OpenID Connect",
};

function labelFor(item: AuthProvider): string {
  if (item.provider === "oidc" && item.name) return item.name;
  return providerLabels[item.provider];
}

function toggleLabelFor(item: AuthProvider): string {
  if (item.provider === "google") return t("settings.instance.google");
  if (item.provider === "github") return t("settings.instance.github");
  if (item.name) return t("settings.instance.oidc", { name: item.name });
  return t("settings.instance.oidcUnnamed");
}

function joinLabelFor(item: AuthProvider): string {
  if (item.name) return t("settings.instance.oidcJoin", { name: item.name });
  return t("settings.instance.oidcJoinUnnamed");
}

export function AuthProvidersSection() {
  const query = useAuthProviders();
  return (
    <Section
      title={t("settings.instance.providers")}
      description={t("settings.instance.providersHint")}
    >
      <Loaded
        query={query}
        skeleton={<div className="h-24 rounded-md border bg-muted/30" aria-hidden="true" />}
      >
        {(items) => (
          <ul className={rowsClass}>
            {items.map((item) => (
              <ProviderRow key={item.provider} item={item} />
            ))}
          </ul>
        )}
      </Loaded>
    </Section>
  );
}

function ProviderRow({ item }: { item: AuthProvider }) {
  const [open, setOpen] = useState(false);
  const panelId = useId();
  const statusLabel = !item.configured
    ? t("settings.instance.providerStatusUnset")
    : item.enabled
      ? t("settings.instance.providerStatusOn")
      : t("settings.instance.providerStatusOff");
  const actionLabel = open
    ? t("settings.instance.providerHide")
    : item.source === "env"
      ? t("settings.instance.providerView")
      : item.configured
        ? t("settings.instance.providerEdit")
        : t("settings.instance.providerSetUp");

  return (
    <li className="py-2">
      <div className="flex min-h-10 flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <span className="font-medium">{labelFor(item)}</span>
          <Badge variant={item.enabled ? "secondary" : "outline"}>{statusLabel}</Badge>
          {item.source === "env" && (
            <Badge variant="outline">{t("settings.instance.providerEnvBadge")}</Badge>
          )}
        </div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          aria-expanded={open}
          aria-controls={panelId}
          onClick={() => setOpen((prev) => !prev)}
        >
          {open ? <ChevronDown aria-hidden="true" /> : <ChevronRight aria-hidden="true" />}
          {actionLabel}
        </Button>
      </div>
      {open && (
        <div id={panelId} className="mt-3 grid min-w-0 gap-4 pb-2">
          <ProviderBody item={item} />
        </div>
      )}
    </li>
  );
}

function ProviderBody({ item }: { item: AuthProvider }) {
  const toggle = useSaveAdminSettings();
  const isGoogle = item.provider === "google";
  const isOIDC = item.provider === "oidc";
  const [savedNotice, setSavedNotice] = useState(false);
  const [domainsSaved, setDomainsSaved] = useState(false);
  const onToggle = (checked: boolean) => {
    setSavedNotice(false);
    setDomainsSaved(false);
    toggle.mutate(
      item.provider === "google"
        ? { google: checked }
        : item.provider === "github"
          ? { github: checked }
          : { oidc: checked },
    );
  };
  const onToggleJoin = (checked: boolean) => {
    setSavedNotice(false);
    toggle.mutate({ oidc_join: checked });
  };

  return (
    <div className="grid min-w-0 gap-4 rounded-md border bg-muted/20 p-4">
      {item.configured && (
        <div className="grid gap-3">
          <CheckRow
            label={toggleLabelFor(item)}
            checked={item.enabled}
            disabled={toggle.isPending}
            onChange={onToggle}
          />
          {isOIDC && item.enabled && (
            <CheckRow
              label={joinLabelFor(item)}
              description={t("settings.instance.oidcJoinHint")}
              checked={item.join}
              disabled={toggle.isPending}
              onChange={onToggleJoin}
            />
          )}
          <FormError error={toggle.error} />
        </div>
      )}

      {isGoogle && item.configured && (
        <div className="border-b pb-4">
          <GoogleDomainsForm
            key={item.allowed_domains.join("\n")}
            domains={item.allowed_domains}
            savedNotice={domainsSaved}
            onSavedNotice={setDomainsSaved}
          />
        </div>
      )}

      <CopyField label={t("settings.instance.providerRedirect")} value={item.redirect_url} />

      {item.source === "env" ? (
        <div className="grid min-w-0 gap-3">
          <p className="text-muted-foreground text-sm">{t("settings.instance.providerEnvHint")}</p>
          <Facts
            items={[
              ...(isOIDC
                ? ([[t("settings.instance.providerIssuer"), item.issuer]] as [string, string][])
                : []),
              [t("settings.instance.providerClientId"), item.client_id],
              [
                t("settings.instance.providerClientSecret"),
                item.has_secret
                  ? t("settings.instance.providerSecretSet")
                  : t("settings.instance.providerSecretUnset"),
              ],
              ...(isOIDC
                ? ([
                    [t("settings.instance.providerOidcName"), item.name || t("auth.signIn.oidc")],
                    [
                      t("settings.instance.providerTrustEmail"),
                      item.trust_email ? t("settings.yes") : t("settings.no"),
                    ],
                  ] as [string, string][])
                : []),
            ]}
          />
        </div>
      ) : (
        <ProviderForm
          key={`${item.provider}:${item.source}`}
          item={item}
          savedNotice={savedNotice}
          onSavedNotice={setSavedNotice}
        />
      )}
    </div>
  );
}

function ProviderForm({
  item,
  savedNotice,
  onSavedNotice,
}: {
  item: AuthProvider;
  savedNotice: boolean;
  onSavedNotice: (shown: boolean) => void;
}) {
  const isOIDC = item.provider === "oidc";
  const save = useSaveAuthProvider();
  const remove = useDeleteAuthProvider();
  const [issuer, setIssuer] = useState(item.issuer);
  const [clientId, setClientId] = useState(item.client_id);
  const [clientSecret, setClientSecret] = useState("");
  const [name, setName] = useState(item.name);
  const [trustEmail, setTrustEmail] = useState(item.trust_email);
  const [errors, setErrors] = useState<{
    issuer?: string;
    clientId?: string;
    clientSecret?: string;
  }>({});
  const [confirmRemove, setConfirmRemove] = useState(false);

  const issuerRef = useRef<HTMLInputElement>(null);
  const clientIdRef = useRef<HTMLInputElement>(null);
  const secretRef = useRef<HTMLInputElement>(null);

  const trimmedIssuer = issuer.trim();
  const trimmedClientId = clientId.trim();
  const trimmedSecret = clientSecret.trim();
  const issuerChanged = isOIDC && item.source === "db" && trimmedIssuer !== item.issuer;
  const clientIdChanged = item.source === "db" && trimmedClientId !== item.client_id;
  const needsSecret = !item.has_secret || issuerChanged || clientIdChanged;

  const clearFeedback = () => {
    save.reset();
    remove.reset();
    onSavedNotice(false);
  };

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    clearFeedback();
    const nextErrors: typeof errors = {};
    if (isOIDC && !trimmedIssuer) {
      nextErrors.issuer = t("settings.instance.providerIssuerRequired");
    }
    if (!trimmedClientId) {
      nextErrors.clientId = t("settings.instance.providerClientIdRequired");
    }
    if (needsSecret && !trimmedSecret) {
      nextErrors.clientSecret =
        issuerChanged || clientIdChanged
          ? isOIDC
            ? t("settings.instance.providerSecretReenterOidc")
            : t("settings.instance.providerSecretReenter")
          : t("settings.instance.providerSecretRequired");
    }
    setErrors(nextErrors);
    if (nextErrors.issuer) {
      issuerRef.current?.focus();
      return;
    }
    if (nextErrors.clientId) {
      clientIdRef.current?.focus();
      return;
    }
    if (nextErrors.clientSecret) {
      secretRef.current?.focus();
      return;
    }

    try {
      const saved = await save.mutateAsync({
        provider: item.provider,
        client_id: trimmedClientId,
        ...(trimmedSecret ? { client_secret: trimmedSecret } : {}),
        ...(isOIDC
          ? {
              issuer: trimmedIssuer,
              name: name.trim(),
              trust_email: trustEmail,
            }
          : {}),
      });
      setIssuer(saved.issuer);
      setClientId(saved.client_id);
      setName(saved.name);
      setTrustEmail(saved.trust_email);
      setClientSecret("");
      onSavedNotice(true);
    } catch {
      // FormError renders the failure below.
    }
  };

  return (
    <>
      <form
        onSubmit={(event) => void handleSubmit(event)}
        noValidate
        className="grid min-w-0 gap-4"
      >
        <FieldGroup>
          {isOIDC && (
            <div className="grid min-w-0 gap-2">
              <TextField
                ref={issuerRef}
                label={t("settings.instance.providerIssuer")}
                description={t("settings.instance.providerIssuerHint")}
                type="url"
                placeholder="https://id.example.com/realms/team"
                value={issuer}
                error={errors.issuer}
                onChange={(event) => {
                  clearFeedback();
                  setErrors((prev) => ({ ...prev, issuer: undefined, clientSecret: undefined }));
                  setIssuer(event.target.value);
                }}
              />
              {issuerChanged && (
                <div
                  role="note"
                  className="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/5 px-3 py-2 text-sm"
                >
                  <AlertTriangle
                    aria-hidden="true"
                    className="mt-0.5 size-4 shrink-0 text-destructive"
                  />
                  <span>{t("settings.instance.providerIssuerChangeWarning")}</span>
                </div>
              )}
            </div>
          )}
          <TextField
            ref={clientIdRef}
            label={t("settings.instance.providerClientId")}
            value={clientId}
            error={errors.clientId}
            autoComplete="off"
            onChange={(event) => {
              clearFeedback();
              setErrors((prev) => ({ ...prev, clientId: undefined, clientSecret: undefined }));
              setClientId(event.target.value);
            }}
          />
          <TextField
            ref={secretRef}
            label={t("settings.instance.providerClientSecret")}
            description={
              item.has_secret
                ? isOIDC
                  ? t("settings.instance.providerSecretKeepOidc")
                  : t("settings.instance.providerSecretKeep")
                : t("settings.instance.providerSecretHint")
            }
            type="password"
            autoComplete="new-password"
            value={clientSecret}
            error={errors.clientSecret}
            onChange={(event) => {
              clearFeedback();
              setErrors((prev) => ({ ...prev, clientSecret: undefined }));
              setClientSecret(event.target.value);
            }}
          />
          {isOIDC && (
            <>
              <TextField
                label={t("settings.instance.providerOidcName")}
                description={t("settings.instance.providerOidcNameHint")}
                maxLength={40}
                value={name}
                onChange={(event) => {
                  clearFeedback();
                  setName(event.target.value);
                }}
              />
              <CheckRow
                label={t("settings.instance.providerTrustEmail")}
                description={t("settings.instance.providerTrustEmailHint")}
                checked={trustEmail}
                onChange={(checked) => {
                  clearFeedback();
                  setTrustEmail(checked);
                }}
              />
            </>
          )}
        </FieldGroup>
        <FormError error={save.error ?? remove.error} />
        <div className="flex flex-wrap items-center gap-2">
          <Button type="submit" pending={save.isPending} disabled={remove.isPending}>
            {t("settings.instance.providerSave")}
          </Button>
          {item.source === "db" && (
            <Button
              type="button"
              variant="outline"
              disabled={save.isPending || remove.isPending}
              onClick={() => setConfirmRemove(true)}
            >
              {t("settings.instance.providerRemove")}
            </Button>
          )}
          {savedNotice && <span role="status">{t("settings.saved")}</span>}
        </div>
      </form>
      {confirmRemove && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open && !remove.isPending) setConfirmRemove(false);
          }}
          title={t("settings.instance.providerRemoveTitle", { name: labelFor(item) })}
          description={t("settings.instance.providerRemoveBody")}
          confirmLabel={t("settings.instance.providerRemoveConfirm")}
          onConfirm={async () => {
            await remove.mutateAsync(item.provider);
            setConfirmRemove(false);
          }}
        />
      )}
    </>
  );
}

function GoogleDomainsForm({
  domains,
  savedNotice,
  onSavedNotice,
}: {
  domains: string[];
  savedNotice: boolean;
  onSavedNotice: (shown: boolean) => void;
}) {
  const save = useSaveAdminSettings();
  const [text, setText] = useState(domains.join("\n"));

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    save.reset();
    onSavedNotice(false);
    const list = text
      .split(/[\n,]+/)
      .map((entry) => entry.trim())
      .filter(Boolean);
    try {
      const saved = await save.mutateAsync({ google_domains: list });
      setText(saved.google_domains.join("\n"));
      onSavedNotice(true);
    } catch {
      // FormError renders the failure below.
    }
  };

  return (
    <form
      onSubmit={(event) => void handleSubmit(event)}
      noValidate
      className="grid min-w-0 grid-cols-1 gap-3"
    >
      <TextAreaField
        label={t("settings.instance.googleDomains")}
        description={t("settings.instance.googleDomainsHint")}
        placeholder="example.com"
        rows={3}
        spellCheck={false}
        autoCapitalize="none"
        autoCorrect="off"
        className="w-full min-w-0 font-mono text-sm"
        value={text}
        onChange={(event) => {
          save.reset();
          onSavedNotice(false);
          setText(event.target.value);
        }}
      />
      <FormError error={save.error} />
      <div className="flex flex-wrap items-center gap-2">
        <Button type="submit" variant="outline" size="sm" pending={save.isPending}>
          {t("settings.instance.googleDomainsSave")}
        </Button>
        {savedNotice && <span role="status">{t("settings.saved")}</span>}
      </div>
    </form>
  );
}
