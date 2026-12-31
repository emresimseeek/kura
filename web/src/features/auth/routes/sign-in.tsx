import { useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { useEffect, useState } from "react";
import { useForm } from "react-hook-form";
import { startSession } from "@/api/account";
import { ApiError, api, isApiError } from "@/api/client";
import { useInstance } from "@/api/instance";
import type { Account, ErrorCode } from "@/api/types";
import { useAction } from "@/api/use-action";
import { FormError } from "@/components/error-state";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { isShortLink } from "@/lib/short-link";
import { rules, submitShown } from "../fields";
import { ProviderButtons } from "../providers";
import { keepReturnPath } from "../return-path";
import { AuthShell, linkClass } from "../shell";

export default function SignInRoute() {
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const instance = useInstance().data;
  const search = useSearch({ strict: false });
  const login = useAction((input: { email: string; password: string; code?: string }) =>
    api.post<Account>("/auth/login", input),
  );
  const [secondStep, setSecondStep] = useState(false);
  const form = useForm({ defaultValues: { email: "", password: "", code: "" } });
  const { errors } = form.formState;
  const rule = rules();

  // One from an earlier try that was given up.
  useEffect(() => keepReturnPath(undefined), []);

  const submit = submitShown(form, async ({ email, password, code }) => {
    try {
      const account = await login.mutateAsync({
        email,
        password,
        code: secondStep ? code.trim() : undefined,
      });
      startSession(queryClient, account);
      await navigate({
        href: search.redirect ?? "/",
        reloadDocument: isShortLink(search.redirect),
      });
    } catch (error) {
      if (isApiError(error, "two_factor_required")) setSecondStep(true);
    }
  });

  // Asking for the code is the next step, not a failure.
  const failure = isApiError(login.error, "two_factor_required")
    ? null
    : (login.error ?? (search.error ? new ApiError(400, search.error as ErrorCode, "") : null));

  return (
    <AuthShell title={t("auth.signIn.title")}>
      <form onSubmit={submit} noValidate className="grid gap-4">
        <TextField
          label={t("auth.email")}
          type="email"
          autoComplete="username"
          autoFocus
          error={errors.email?.message}
          {...form.register("email", rule.email)}
        />
        <TextField
          label={t("auth.password")}
          type="password"
          autoComplete="current-password"
          error={errors.password?.message}
          {...form.register("password", rule.required)}
        />
        {secondStep && (
          <TextField
            label={t("auth.signIn.code")}
            description={t("auth.signIn.codeHint")}
            autoComplete="one-time-code"
            autoFocus
            error={errors.code?.message}
            {...form.register("code", rule.required)}
          />
        )}
        {/* Provider-neutral: oauth_unreachable can also come from Google, not only OIDC. */}
        <FormError error={failure} />
        <Button type="submit" pending={login.isPending}>
          {t("auth.signIn.submit")}
        </Button>
      </form>
      <ProviderButtons />
      <div className="flex flex-wrap justify-center gap-4">
        <Link to="/forgot-password" className={linkClass}>
          {t("auth.signIn.forgot")}
        </Link>
        {instance?.registration === "open" && (
          <Link to="/register" search={{ redirect: search.redirect }} className={linkClass}>
            {t("auth.signIn.register")}
          </Link>
        )}
      </div>
    </AuthShell>
  );
}
