import { useSearch } from "@tanstack/react-router";
import { useForm } from "react-hook-form";
import { api } from "@/api/client";
import { useAction } from "@/api/use-action";
import { FormError } from "@/components/error-state";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { rules, submitShown } from "../fields";
import { AuthShell, linkClass } from "../shell";

export default function ResetPasswordRoute() {
  const { token } = useSearch({ strict: false }) as { token?: string };
  const reset = useAction((password: string) =>
    api.post("/auth/reset-password", { token, password }),
  );
  const form = useForm({ defaultValues: { password: "" } });
  const submit = submitShown(form, ({ password }) => reset.mutate(password));
  // A full load, because this screen may be opened while another account is signed in.
  const signIn = (
    <p className="text-center">
      <a href="/sign-in" className={linkClass}>
        {t("auth.backToSignIn")}
      </a>
    </p>
  );

  return (
    <AuthShell
      title={t("auth.reset.title")}
      description={token ? undefined : t("auth.reset.noToken")}
    >
      {reset.isSuccess ? (
        <p role="status" className="text-center">
          {t("auth.reset.done")}
        </p>
      ) : (
        token && (
          <form onSubmit={submit} noValidate className="grid gap-4">
            <TextField
              label={t("auth.newPassword")}
              type="password"
              autoComplete="new-password"
              autoFocus
              description={t("auth.passwordHint")}
              error={form.formState.errors.password?.message}
              {...form.register("password", rules().newPassword)}
            />
            <FormError error={reset.error} />
            <Button type="submit" pending={reset.isPending}>
              {t("auth.reset.submit")}
            </Button>
          </form>
        )
      )}
      {signIn}
    </AuthShell>
  );
}
