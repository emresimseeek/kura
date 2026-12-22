import { Check, Copy } from "lucide-react";
import { type ComponentProps, type FormEvent, type ReactNode, useId, useState } from "react";
import { Choice } from "@/components/choice";
import { FormError } from "@/components/error-state";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogBody,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { RadioGroupItem } from "@/components/ui/radio-group";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { copyText } from "@/lib/clipboard";

export function SelectField({
  label,
  description,
  ...choice
}: ComponentProps<typeof Choice> & { label: string; description?: ReactNode }) {
  const id = useId();
  return (
    <Field>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <Choice id={id} className="w-full" {...choice} />
      {description && <FieldDescription>{description}</FieldDescription>}
    </Field>
  );
}

export function TextAreaField({
  label,
  ...props
}: ComponentProps<typeof Textarea> & { label: string }) {
  const id = useId();
  return (
    <Field>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <Textarea id={id} {...props} />
    </Field>
  );
}

interface ToggleProps {
  label: ReactNode;
  description?: ReactNode;
  checked: boolean;
  onChange: (checked: boolean) => void;
  disabled?: boolean;
}

export function CheckRow({ label, description, checked, onChange, disabled }: ToggleProps) {
  const id = useId();
  return (
    <div className="flex items-start gap-2">
      <Checkbox
        id={id}
        checked={checked}
        disabled={disabled}
        onCheckedChange={(next) => onChange(next === true)}
        className="mt-0.5"
      />
      <label htmlFor={id} className="min-w-0">
        {label}
        {description && <span className="block text-muted-foreground">{description}</span>}
      </label>
    </div>
  );
}

/** One choice of a RadioGroup. */
export function RadioRow({
  value,
  label,
  description,
  disabled,
}: {
  value: string;
  label: ReactNode;
  description?: ReactNode;
  disabled?: boolean;
}) {
  const id = useId();
  return (
    <div className="flex items-start gap-2">
      <RadioGroupItem
        id={id}
        value={value}
        disabled={disabled}
        aria-describedby={description ? `${id}-hint` : undefined}
        className="mt-0.5"
      />
      <div className="min-w-0">
        <label htmlFor={id}>{label}</label>
        {description && (
          <p id={`${id}-hint`} className="text-muted-foreground">
            {description}
          </p>
        )}
      </div>
    </div>
  );
}

export function SwitchRow({ label, description, checked, onChange, disabled }: ToggleProps) {
  const id = useId();
  return (
    <div className="flex items-start justify-between gap-4">
      <label htmlFor={id} className="min-w-0">
        <span className="font-medium">{label}</span>
        {description && <span className="block text-muted-foreground">{description}</span>}
      </label>
      <Switch id={id} checked={checked} disabled={disabled} onCheckedChange={onChange} />
    </div>
  );
}

/** A value to copy, such as a link or a token that is shown only once. */
export function CopyField({
  label,
  value,
  once,
}: {
  label: string;
  value: string;
  once?: boolean;
}) {
  const id = useId();
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    setCopied(await copyText(value));
  };
  return (
    <Field>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <div className="flex gap-2">
        <Input
          id={id}
          readOnly
          value={value}
          className="font-mono"
          onFocus={(event) => event.target.select()}
        />
        <Button type="button" variant="outline" onClick={() => void copy()}>
          {copied ? <Check aria-hidden="true" /> : <Copy aria-hidden="true" />}
          <span aria-live="polite">{copied ? t("settings.copied") : t("settings.copy")}</span>
        </Button>
      </div>
      {once && <FieldDescription>{t("settings.shownOnce")}</FieldDescription>}
    </Field>
  );
}

/** Several lines to copy, such as a configuration. They break where they do not fit. */
export function CopyBlock({
  label,
  value,
  description,
}: {
  label: string;
  value: string;
  description?: ReactNode;
}) {
  const id = useId();
  const [copied, setCopied] = useState(false);
  return (
    <section aria-labelledby={id} className="grid min-w-0 gap-2">
      <div>
        <h3 id={id} className="font-medium">
          {label}
        </h3>
        {description && <p className="text-muted-foreground">{description}</p>}
      </div>
      <div className="flex items-start gap-2 rounded-lg border bg-muted/50 py-1.5 pr-1.5 pl-3">
        <pre className="min-w-0 flex-1 whitespace-pre-wrap break-all py-1 font-mono text-xs">
          {value}
        </pre>
        <Button
          type="button"
          variant="outline"
          size="sm"
          aria-describedby={id}
          onClick={() => void copyText(value).then(setCopied)}
        >
          {copied ? <Check aria-hidden="true" /> : <Copy aria-hidden="true" />}
          <span aria-live="polite">{copied ? t("settings.copied") : t("settings.copy")}</span>
        </Button>
      </div>
    </section>
  );
}

interface FormDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description?: ReactNode;
  className?: string;
  /** Only its buttons close it, because it shows something that cannot be seen again. */
  stays?: boolean;
  children: ReactNode;
}

/**
 * A dialog whose content is built anew each time it opens, so forms start fresh. Give it a Form, or a
 * DialogBody for content that can be long.
 */
export function Modal({
  open,
  onOpenChange,
  title,
  description,
  className,
  stays,
  children,
}: FormDialogProps) {
  const stay = stays ? (event: Event) => event.preventDefault() : undefined;
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        className={className}
        onInteractOutside={stay}
        onEscapeKeyDown={stay}
        {...(description ? {} : { "aria-describedby": undefined })}
      >
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          {description && <DialogDescription>{description}</DialogDescription>}
        </DialogHeader>
        {children}
      </DialogContent>
    </Dialog>
  );
}

interface FormProps {
  /** Gets what the named fields show. Resolves when done. A failure stays on screen through error. */
  onSubmit: (shown: FormData) => Promise<unknown>;
  submitLabel: string;
  pending?: boolean;
  error?: unknown;
  disabled?: boolean;
  /** For a form that stands on the page, not in a dialog. */
  inline?: boolean;
  children: ReactNode;
}

export function Form({
  onSubmit,
  submitLabel,
  pending,
  error,
  disabled,
  inline,
  children,
}: FormProps) {
  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    // The failure is kept by the mutation and shown below.
    onSubmit(new FormData(event.currentTarget)).catch(() => {});
  };
  const button = (
    <Button type="submit" pending={pending} disabled={disabled}>
      {submitLabel}
    </Button>
  );
  return (
    <form onSubmit={submit} className={inline ? "grid gap-4" : "contents"}>
      {inline ? children : <DialogBody>{children}</DialogBody>}
      <FormError error={error} />
      {inline ? (
        <div>{button}</div>
      ) : (
        <DialogFooter>
          <DialogClose asChild>
            <Button variant="outline">{t("common.cancel")}</Button>
          </DialogClose>
          {button}
        </DialogFooter>
      )}
    </form>
  );
}

/** Ends a dialog that has done its work and now shows something to keep. */
export function DoneFooter({ onDone, children }: { onDone: () => void; children?: ReactNode }) {
  return (
    <DialogFooter>
      {children}
      <Button onClick={onDone}>{t("settings.done")}</Button>
    </DialogFooter>
  );
}
