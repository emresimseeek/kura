import { t } from "@/i18n";

export const timeZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone;

/** Rules for react-hook-form. Call them while rendering, so the text is in the right language. */
export function rules() {
  const required = t("common.required");
  return {
    required: { required },
    email: {
      required,
      pattern: { value: /^\s*[^\s@]+@[^\s@]+\s*$/, message: t("auth.emailInvalid") },
    },
    newPassword: {
      required,
      minLength: { value: 10, message: t("auth.passwordShort") },
    },
  };
}
