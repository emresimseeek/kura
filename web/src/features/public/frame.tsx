import { Link, useRouter } from "@tanstack/react-router";
import { Eye, Lock } from "lucide-react";
import type { ReactNode } from "react";
import { markedAccount } from "@/api/session";
import { EmptyState } from "@/components/empty-state";
import { Actions, ViewLine } from "@/components/layout";
import { Logo } from "@/components/logo";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { visitorHeaderClass } from "./skeletons";

interface SignInProps {
  /** Where signing in leads, such as the same page as its readers with an account see it. */
  back?: string;
  variant?: "default" | "outline";
  preview?: boolean;
}

/** Offers the sign-in, or the way into Kura to who is signed in already. */
function SignIn({ back, variant = "outline", preview = false }: SignInProps) {
  // A preview shows the button as a visitor reads it.
  const signedIn = !preview && markedAccount() !== null;
  // Opening Kura from a public screen must not lead to that screen again.
  const redirect = signedIn && back?.startsWith("/public/") ? undefined : back;
  return (
    <Button asChild variant={variant} size="sm">
      {/* Loading it ahead would ask for the account, which a visitor is refused. */}
      <Link to="/sign-in" search={{ redirect }} preload={false}>
        {t(signedIn ? "wiki.public.open" : "wiki.public.signIn")}
      </Link>
    </Button>
  );
}

function PreviewLine() {
  const router = useRouter();
  const leave = () => {
    if (router.history.canGoBack()) router.history.back();
    else void router.navigate({ to: "/" });
  };
  return (
    <ViewLine
      end={
        <Button variant="ghost" size="sm" onClick={leave}>
          {t("wiki.public.back")}
        </Button>
      }
    >
      <Eye aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
      <p className="min-w-0 flex-1 text-muted-foreground">{t("wiki.public.preview")}</p>
    </ViewLine>
  );
}

interface VisitorHeaderProps {
  title?: string;
  icon?: ReactNode;
  /** What the title is of, in quiet words behind it. */
  detail?: string;
  /** The title is the h1, where nothing else names the screen. */
  heading?: boolean;
  back?: string;
  preview?: boolean;
  /** Buttons before the sign-in. */
  children?: ReactNode;
}

/** The top of every screen for visitors. */
export function VisitorHeader({
  title,
  icon,
  detail,
  heading,
  back,
  preview,
  children,
}: VisitorHeaderProps) {
  const Title = heading ? "h1" : "p";
  return (
    <>
      <header data-edges="" className={visitorHeaderClass}>
        <Logo className="h-5" />
        {title !== undefined && (
          <Title className="flex min-w-0 items-center gap-2 font-semibold">
            {icon}
            <span className="truncate">{title}</span>
          </Title>
        )}
        {detail && <span className="shrink-0 text-muted-foreground @max-xl:hidden">{detail}</span>}
        <Actions>
          {children}
          <SignIn back={back} preview={preview} />
        </Actions>
      </header>
      {preview && <PreviewLine />}
    </>
  );
}

/**
 * For an address that shows nothing to a visitor. It does not say whether something is there, only
 * that signing in may show it.
 */
export function NotPublic({ title, back }: { title: string; back?: string }) {
  return (
    <EmptyState
      icon={Lock}
      heading
      title={title}
      description={t("wiki.public.missingDescription")}
      action={<SignIn back={back} variant="default" />}
    />
  );
}
