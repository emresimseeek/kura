import { Placeholder } from "@/components/placeholder";
import { t } from "@/i18n";

export default function ForgotPasswordRoute() {
  return (
    <main className="mx-auto flex min-h-full max-w-sm flex-col justify-center p-6">
      <h1 className="text-center font-semibold text-lg tracking-tight">
        {t("auth.forgotPassword.title")}
      </h1>
      <Placeholder />
    </main>
  );
}
