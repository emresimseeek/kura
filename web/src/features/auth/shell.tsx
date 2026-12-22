import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { ScrollArea } from "@/components/layout";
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
  title: ReactNode;
  description?: ReactNode;
  /** Why the screen cannot do what it is for. */
  failure?: unknown;
  children: ReactNode;
}) {
  return (
    <main className="flex h-full flex-col">
      <ScrollArea tabIndex={-1}>
        <div className="m-auto flex w-full max-w-sm flex-col gap-6 p-6">
          {picture}
          <div className="text-center">
            <h1 className="font-semibold text-lg tracking-tight">{title}</h1>
            {description && (
              <div className="mt-1 text-balance text-muted-foreground">{description}</div>
            )}
            {failure !== undefined && failure !== null && (
              <p role="alert" className="mt-1 text-balance text-muted-foreground">
                {errorMessage(failure)}
              </p>
            )}
          </div>
          {children}
        </div>
      </ScrollArea>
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
