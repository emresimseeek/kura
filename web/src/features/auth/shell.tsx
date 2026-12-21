import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { Logo } from "@/components/logo";
import { t } from "@/i18n";

/** The centered column of every screen without a session. */
export function AuthShell({
  title,
  description,
  children,
}: {
  title: string;
  description?: ReactNode;
  children: ReactNode;
}) {
  return (
    <main className="mx-auto flex min-h-full w-full max-w-sm flex-col justify-center gap-6 p-6">
      <Logo className="mx-auto" />
      <div className="text-center">
        <h1 className="font-semibold text-lg tracking-tight">{title}</h1>
        {description && <p className="mt-1 text-balance text-muted-foreground">{description}</p>}
      </div>
      {children}
    </main>
  );
}

export const linkClass =
  "rounded-sm text-primary underline decoration-primary/50 underline-offset-4 outline-none hover:decoration-primary focus-visible:ring-2 focus-visible:ring-ring";

export function BackToSignIn() {
  return (
    <p className="text-center">
      <Link to="/sign-in" className={linkClass}>
        {t("auth.backToSignIn")}
      </Link>
    </p>
  );
}
