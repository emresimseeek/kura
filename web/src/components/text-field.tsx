import { type ComponentProps, type ReactNode, useId } from "react";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";

interface TextFieldProps extends ComponentProps<"input"> {
  label: ReactNode;
  description?: ReactNode;
  error?: string;
}

/** A labelled input. Works with react-hook-form: <TextField label="…" {...register("name")} />. */
export function TextField({ label, description, error, id, className, ...input }: TextFieldProps) {
  const ownId = useId();
  const inputId = id ?? ownId;
  const hints = [description && `${inputId}-description`, error && `${inputId}-error`];
  return (
    <Field data-invalid={Boolean(error)} className={className}>
      <FieldLabel htmlFor={inputId}>{label}</FieldLabel>
      <Input
        id={inputId}
        aria-invalid={Boolean(error)}
        aria-describedby={hints.filter(Boolean).join(" ") || undefined}
        {...input}
      />
      {description && (
        <FieldDescription id={`${inputId}-description`}>{description}</FieldDescription>
      )}
      {error && <FieldError id={`${inputId}-error`}>{error}</FieldError>}
    </Field>
  );
}

/** The same for a text of several lines. */
export function TextAreaField({
  label,
  description,
  error,
  id,
  ...props
}: ComponentProps<"textarea"> & { label: string; description?: ReactNode; error?: string }) {
  const ownId = useId();
  const inputId = id ?? ownId;
  const hints = [description && `${inputId}-description`, error && `${inputId}-error`];
  return (
    <Field data-invalid={Boolean(error)}>
      <FieldLabel htmlFor={inputId}>{label}</FieldLabel>
      <Textarea
        id={inputId}
        aria-invalid={Boolean(error)}
        aria-describedby={hints.filter(Boolean).join(" ") || undefined}
        {...props}
      />
      {description && (
        <FieldDescription id={`${inputId}-description`}>{description}</FieldDescription>
      )}
      {error && <FieldError id={`${inputId}-error`}>{error}</FieldError>}
    </Field>
  );
}
