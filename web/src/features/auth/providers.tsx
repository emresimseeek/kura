import { useSearch } from "@tanstack/react-router";
import { apiUrl } from "@/api/client";
import { useInstance } from "@/api/instance";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { keepReturnPath } from "./return-path";

/** Sign-in buttons for the providers this server has switched on. */
export function ProviderButtons({ invite }: { invite?: string }) {
  const providers = useInstance().data?.providers ?? [];
  // The router has checked that it stays on this site.
  const { redirect } = useSearch({ strict: false });
  if (providers.length === 0) return null;
  return (
    <div className="grid gap-2">
      <p className="text-center text-muted-foreground text-xs">{t("auth.signIn.or")}</p>
      {providers.map((provider) => (
        <Button key={provider} variant="outline" asChild>
          <a
            href={apiUrl(`/auth/oauth/${provider}`, { invite })}
            onClick={() => keepReturnPath(redirect)}
          >
            {t(`auth.signIn.${provider}`)}
          </a>
        </Button>
      ))}
    </div>
  );
}
