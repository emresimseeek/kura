import { useQuery } from "@tanstack/react-query";
import { useSearch } from "@tanstack/react-router";
import { api } from "@/api/client";
import { ErrorState } from "@/components/error-state";
import { TextSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { AuthShell } from "../shell";

export default function VerifyEmailRoute() {
  const { token = "" } = useSearch({ strict: false }) as { token?: string };
  // A query, so the link is used once even when the screen is drawn twice.
  const verify = useQuery({
    queryKey: ["verify-email", token],
    queryFn: async () => {
      await api.post("/auth/verify-email", { token });
      return true;
    },
    staleTime: Number.POSITIVE_INFINITY,
    retry: false,
  });
  if (verify.isPending) return <TextSkeleton />;
  return (
    <AuthShell title={t("auth.verify.title")}>
      {verify.isError ? (
        <ErrorState error={verify.error} />
      ) : (
        <p role="status" className="text-center">
          {t("auth.verify.done")}
        </p>
      )}
      <Button asChild variant="outline">
        <a href="/">{t("auth.verify.continue")}</a>
      </Button>
    </AuthShell>
  );
}
