import { useForm } from "react-hook-form";
import { api } from "@/api/client";
import { useInstance } from "@/api/instance";
import { useAction } from "@/api/use-action";
import { FormError } from "@/components/error-state";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { PendingScreen } from "@/features/shell/pending";
import { t } from "@/i18n";
import { rules, submitShown } from "../fields";
import { AuthShell, BackToSignIn } from "../shell";

export default function ForgotPasswordRoute() {
  const instance = useInstance().data;
  const send = useAction((email: string) => api.post("/auth/forgot-password", { email }));
  const form = useForm({ defaultValues: { email: "" } });
  if (!instance) return <PendingScreen />;

  const submit = submitShown(form, ({ email }) => send.mutate(email));
  return (
    <AuthShell
      title={t("auth.forgot.title")}
      description={instance.email ? t("auth.forgot.description") : t("auth.forgot.noEmail")}
    >
      {instance.email &&
        (send.isSuccess ? (
          <p role="status" className="text-center">
            {t("auth.forgot.sent", { email: send.variables })}
          </p>
        ) : (
          <form onSubmit={submit} noValidate className="grid gap-4">
            <TextField
              label={t("auth.email")}
              type="email"
              autoComplete="email"
              autoFocus
              error={form.formState.errors.email?.message}
              {...form.register("email", rules().email)}
            />
            <FormError error={send.error} />
            <Button type="submit" pending={send.isPending}>
              {t("auth.forgot.submit")}
            </Button>
          </form>
        ))}
      <BackToSignIn />
    </AuthShell>
  );
}
