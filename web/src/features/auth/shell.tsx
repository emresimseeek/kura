import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { Logo } from "@/components/logo";
import { t } from "@/i18n";
import { errorMessage } from "@/lib/errors";

/** The centered column of every screen outside the app, such as sign-in. */
export function AuthShell({
  picture = <Logo className="mx-auto" />,
  title,
  description,
  failure,
  children,
}: {
  /** The logo, or the face of whom the screen is about. */
  picture?: ReactNode;
  title: string;
  description?: ReactNode;
  /** Why the screen cannot do what it is for. */
  failure?: unknown;
  children: ReactNode;
}) {
  return (
    <main className="mx-auto flex min-h-full w-full max-w-sm flex-col justify-center gap-6 p-6">
      {picture}
      <div className="text-center">
        <h1 className="font-semibold text-lg tracking-tight">{title}</h1>
        {description && <p className="mt-1 text-balance text-muted-foreground">{description}</p>}
        {failure !== undefined && failure !== null && (
          <p role="alert" className="mt-1 text-balance text-muted-foreground">
            {errorMessage(failure)}
          </p>
        )}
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
