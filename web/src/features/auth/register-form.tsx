import { useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { useForm } from "react-hook-form";
import { startSession } from "@/api/account";
import { api, isApiError } from "@/api/client";
import type { Account } from "@/api/types";
import { useAction } from "@/api/use-action";
import { FormError } from "@/components/error-state";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { getLocale, t } from "@/i18n";
import { isShortLink } from "@/lib/short-link";
import { rules, submitShown, timeZone } from "./fields";

interface RegisterFormProps {
  /** The invitation token and the address it was sent to. */
  invite?: string;
  email?: string;
  submitLabel: string;
  redirect?: string;
}

export function RegisterForm({ invite, email = "", submitLabel, redirect }: RegisterFormProps) {
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const register = useAction(async (input: { name: string; email: string; password: string }) => {
    const account = await api.post<Account>("/auth/register", {
      ...input,
      invite,
      time_zone: timeZone(),
    });
    // The new account follows the language of the browser.
    if (account.locale !== getLocale()) {
      // The account exists by now, so a failure here must not look like a failed sign-up.
      return api.patch<Account>("/me", { locale: getLocale() }).catch(() => account);
    }
    return account;
  });
  const form = useForm({ defaultValues: { name: "", email, password: "" } });
  const { errors } = form.formState;
  const rule = rules();

  const submit = submitShown(form, async (input) => {
    try {
      startSession(queryClient, await register.mutateAsync(input));
      await navigate({ href: redirect ?? "/", reloadDocument: isShortLink(redirect) });
    } catch {
      // Shown below from register.error.
    }
  });

  // The account exists now, but opens only with the link in the mail.
  if (isApiError(register.error, "email_unverified")) {
    return (
      <p role="status" className="text-center">
        {t("auth.register.checkMail", { email: register.variables?.email ?? "" })}
      </p>
    );
  }
  return (
    <form onSubmit={submit} noValidate className="grid gap-4">
      <TextField
        label={t("auth.name")}
        autoComplete="name"
        error={errors.name?.message}
        {...form.register("name", rule.required)}
      />
      <TextField
        label={t("auth.email")}
        type="email"
        autoComplete="email"
        readOnly={Boolean(invite && email)}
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
      <FormError error={register.error} />
      <Button type="submit" pending={register.isPending}>
        {submitLabel}
      </Button>
    </form>
  );
}
