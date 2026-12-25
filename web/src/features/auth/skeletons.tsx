import { useSearch } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { useInstance } from "@/api/instance";
import { Blank, Line, Loading, Waiting } from "@/components/skeletons";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { OAuthCard } from "./oauth-card";
import { ProviderButtons } from "./providers";
import { AuthShell, linkClass } from "./shell";

/* A form that is still empty is known as a whole, so only its answers are missing here. */

const Form = ({ children }: { children: ReactNode }) => (
  <div className="grid gap-4">{children}</div>
);

function Links({ children }: { children: ReactNode }) {
  return <div className="flex flex-wrap justify-center gap-4">{children}</div>;
}

const Middle = ({ width, small }: { width: number; small?: boolean }) => (
  <Loading>
    <Line small={small} width={width} className="justify-center" />
  </Loading>
);

const BackLink = () => (
  <p className="text-center">
    <span className={linkClass}>{t("auth.backToSignIn")}</span>
  </p>
);

function NewAccountFields() {
  return (
    <>
      <TextField label={t("auth.name")} />
      <TextField label={t("auth.email")} />
      <TextField label={t("auth.password")} description={t("auth.passwordHint")} />
    </>
  );
}

export function SignInScreenSkeleton() {
  const instance = useInstance().data;
  return (
    <AuthShell title={t("auth.signIn.title")}>
      <Form>
        <TextField label={t("auth.email")} />
        <TextField label={t("auth.password")} />
        <Button>{t("auth.signIn.submit")}</Button>
      </Form>
      <ProviderButtons />
      {instance ? (
        <Links>
          <span className={linkClass}>{t("auth.signIn.forgot")}</span>
          {instance.registration === "open" && (
            <span className={linkClass}>{t("auth.signIn.register")}</span>
          )}
        </Links>
      ) : (
        <Middle width={220} />
      )}
    </AuthShell>
  );
}

export function RegisterScreenSkeleton() {
  return (
    <AuthShell title={t("auth.register.title")}>
      <Form>
        <NewAccountFields />
        <Button>{t("auth.register.submit")}</Button>
      </Form>
      <ProviderButtons />
      <p className="text-center">
        <span className={linkClass}>{t("auth.register.haveAccount")}</span>
      </p>
    </AuthShell>
  );
}

export function ForgotPasswordScreenSkeleton() {
  return (
    <AuthShell title={t("auth.forgot.title")} description={t("auth.forgot.description")}>
      <Form>
        <TextField label={t("auth.email")} />
        <Button>{t("auth.forgot.submit")}</Button>
      </Form>
      <BackLink />
    </AuthShell>
  );
}

export function ResetPasswordScreenSkeleton() {
  const { token } = useSearch({ strict: false }) as { token?: string };
  return (
    <AuthShell
      title={t("auth.reset.title")}
      description={token ? undefined : t("auth.reset.noToken")}
    >
      {token && (
        <Form>
          <TextField label={t("auth.newPassword")} description={t("auth.passwordHint")} />
          <Button>{t("auth.reset.submit")}</Button>
        </Form>
      )}
      <BackLink />
    </AuthShell>
  );
}

export function SetupScreenSkeleton() {
  return (
    <AuthShell title={t("auth.setup.title")} description={t("auth.setup.description")}>
      <Form>
        <NewAccountFields />
        <TextField label={t("auth.workspaceName")} />
        <Button>{t("auth.setup.submit")}</Button>
      </Form>
    </AuthShell>
  );
}

export function VerifyEmailScreenSkeleton() {
  return (
    <AuthShell title={t("auth.verify.title")}>
      <Middle width={240} />
      <Blank className="grid">
        <Button>{t("auth.verify.continue")}</Button>
      </Blank>
    </AuthShell>
  );
}

export function InviteScreenSkeleton() {
  return (
    <AuthShell
      title={t("auth.invite.title")}
      description={
        <Waiting className="grid justify-items-center">
          <Line width={320} />
          <Line width={180} />
        </Waiting>
      }
    >
      <Blank className="grid">
        <Button>{t("auth.invite.accept")}</Button>
      </Blank>
      <Middle small width={160} />
    </AuthShell>
  );
}

export function OAuthAuthorizeScreenSkeleton() {
  return (
    <OAuthCard>
      <div className="mb-6 flex items-center gap-3.5">
        <Waiting className="size-[30px] shrink-0 rounded-lg bg-muted" />
        <Waiting className="grid min-w-0">
          <Line width={240} className="h-[26px]" />
          <Line width={180} className="h-5" />
        </Waiting>
      </div>
      <div className="mb-6 divide-y divide-border border-y border-border">
        {[t("auth.oauth.workspace"), t("auth.oauth.access"), t("auth.oauth.computer")].map(
          (label) => (
            <div key={label} className="flex min-h-12 items-center justify-between gap-4 py-2">
              <span className="shrink-0 text-muted-foreground">{label}</span>
              <Waiting>
                <Line width={120} />
              </Waiting>
            </div>
          ),
        )}
      </div>
      <div className="grid grid-cols-2 gap-3">
        <Blank className="grid">
          <Button className="h-9">{t("auth.oauth.cancel")}</Button>
        </Blank>
        <Blank className="grid">
          <Button className="h-9">{t("auth.oauth.allow")}</Button>
        </Blank>
      </div>
    </OAuthCard>
  );
}
