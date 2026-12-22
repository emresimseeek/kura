import { useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { useForm } from "react-hook-form";
import { startSession } from "@/api/account";
import { api } from "@/api/client";
import type { Account } from "@/api/types";
import { useAction } from "@/api/use-action";
import { FormError } from "@/components/error-state";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { getLocale, t } from "@/i18n";
import { rules, submitShown, timeZone } from "../fields";
import { AuthShell } from "../shell";

export default function SetupRoute() {
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const setup = useAction(
    (input: { name: string; email: string; password: string; workspace: string }) =>
      api.post<Account>("/setup", { ...input, locale: getLocale(), time_zone: timeZone() }),
  );
  const form = useForm({ defaultValues: { name: "", email: "", password: "", workspace: "" } });
  const { errors } = form.formState;
  const rule = rules();

  const submit = submitShown(form, async (input) => {
    try {
      const account = await setup.mutateAsync(input);
      // This empties the cache, so the guard asks again and learns that setup is over.
      startSession(queryClient, account);
      await navigate({ to: "/" });
    } catch {
      // Shown below from setup.error.
    }
  });

  return (
    <AuthShell title={t("auth.setup.title")} description={t("auth.setup.description")}>
      <form onSubmit={submit} noValidate className="grid gap-4">
        <TextField
          label={t("auth.name")}
          autoComplete="name"
          autoFocus
          error={errors.name?.message}
          {...form.register("name", rule.required)}
        />
        <TextField
          label={t("auth.email")}
          type="email"
          autoComplete="email"
          error={errors.email?.message}
          {...form.register("email", rule.email)}
        />
        <TextField
          label={t("auth.password")}
          type="password"
          autoComplete="new-password"
          description={t("auth.passwordHint")}
          error={errors.password?.message}
          {...form.register("password", rule.newPassword)}
        />
        <TextField
          label={t("auth.workspaceName")}
          autoComplete="organization"
          error={errors.workspace?.message}
          {...form.register("workspace", rule.required)}
        />
        <FormError error={setup.error} />
        <Button type="submit" pending={setup.isPending}>
          {t("auth.setup.submit")}
        </Button>
      </form>
    </AuthShell>
  );
}
