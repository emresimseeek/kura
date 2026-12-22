import type { FormEvent } from "react";
import type { FieldValues, Path, PathValue, SubmitHandler, UseFormReturn } from "react-hook-form";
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

/**
 * Submits what the fields show. A password manager can fill a field without the form noticing, and
 * the form would then send what stood there before.
 */
export function submitShown<Values extends FieldValues>(
  form: UseFormReturn<Values>,
  send: SubmitHandler<Values>,
) {
  return (event: FormEvent<HTMLFormElement>) => {
    for (const [name, value] of new FormData(event.currentTarget)) {
      form.setValue(name as Path<Values>, value as PathValue<Values, Path<Values>>);
    }
    return form.handleSubmit(send)(event);
  };
}
