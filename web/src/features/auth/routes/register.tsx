import { Link, useSearch } from "@tanstack/react-router";
import { useInstance } from "@/api/instance";
import { PendingScreen } from "@/features/shell/pending";
import { t } from "@/i18n";
import { ProviderButtons } from "../providers";
import { RegisterForm } from "../register-form";
import { AuthShell, BackToSignIn, linkClass } from "../shell";

export default function RegisterRoute() {
  const instance = useInstance().data;
  const { invite, redirect } = useSearch({ strict: false });
  if (!instance) return <PendingScreen />;

  // An invitation works while sign-up is closed, and its own screen knows the address.
  if (invite) {
    return (
      <AuthShell title={t("auth.register.title")}>
        <p className="text-center">
          <Link to="/invite/$token" params={{ token: invite }} className={linkClass}>
            {t("auth.invite.title")}
          </Link>
        </p>
      </AuthShell>
    );
  }
  if (instance.registration !== "open") {
    return (
      <AuthShell title={t("auth.register.title")} description={t("auth.register.closed")}>
        <BackToSignIn />
      </AuthShell>
    );
  }
  return (
    <AuthShell title={t("auth.register.title")}>
      <RegisterForm submitLabel={t("auth.register.submit")} redirect={redirect} />
      <ProviderButtons />
      <p className="text-center">
        <Link to="/sign-in" search={{ redirect }} className={linkClass}>
          {t("auth.register.haveAccount")}
        </Link>
      </p>
    </AuthShell>
  );
}
