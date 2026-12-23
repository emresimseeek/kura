import { useSearch } from "@tanstack/react-router";
import { apiUrl } from "@/api/client";
import { useInstance, useProviderText } from "@/api/instance";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { keepReturnPath } from "./return-path";

/** Sign-in buttons for the providers this server has switched on. */
export function ProviderButtons({ invite }: { invite?: string }) {
  const providers = useInstance().data?.providers ?? [];
  // The router has checked that it stays on this site.
  const { redirect } = useSearch({ strict: false });
  const textOf = useProviderText();
  if (providers.length === 0) return null;
  return (
    <div className="grid grid-cols-1 gap-2">
      <p className="text-center text-muted-foreground text-xs">{t("auth.signIn.or")}</p>
      {providers.map((provider) => {
        const label = textOf("auth.signIn.continueWith", provider);
        return (
          <Button key={provider} variant="outline" asChild>
            <a
              href={apiUrl(`/auth/oauth/${provider}`, { invite })}
              title={label}
              onClick={() => keepReturnPath(redirect)}
            >
              <span className="truncate">{label}</span>
            </a>
          </Button>
        );
      })}
    </div>
  );
}
