import { Check, Copy } from "lucide-react";
import { type ComponentProps, type FormEvent, type ReactNode, useId, useState } from "react";
import { FormError } from "@/components/error-state";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { copyText } from "@/lib/clipboard";
import { cn } from "@/lib/utils";

export interface Option {
  value: string;
  label: ReactNode;
}

// The select component has no empty value, so "" travels under this name.
const empty = "__empty__";

interface PickerProps {
  value: string;
  onChange: (value: string) => void;
  options: readonly Option[];
  id?: string;
  "aria-label"?: string;
  disabled?: boolean;
  className?: string;
}

export function Picker({ value, onChange, options, className, disabled, ...trigger }: PickerProps) {
  return (
    <Select
      value={value || empty}
      onValueChange={(next) => onChange(next === empty ? "" : next)}
      disabled={disabled}
    >
      <SelectTrigger className={className} {...trigger}>
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {options.map((option) => (
          <SelectItem key={option.value} value={option.value || empty}>
            {option.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

export function SelectField({
  label,
  description,
  ...picker
}: PickerProps & { label: string; description?: ReactNode }) {
  const id = useId();
  return (
    <Field>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <Picker id={id} className="w-full" {...picker} />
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

interface FormDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description?: ReactNode;
  className?: string;
  children: ReactNode;
}

/** A dialog whose content is built anew each time it opens, so forms start fresh. */
export function Modal({
  open,
  onOpenChange,
  title,
  description,
  className,
  children,
}: FormDialogProps) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        className={cn("max-h-[calc(100dvh-2rem)] overflow-y-auto sm:max-w-md", className)}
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
  /** Resolves when done. A failure stays on screen through error. */
  onSubmit: () => Promise<unknown>;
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
  const submit = (event: FormEvent) => {
    event.preventDefault();
    // The failure is kept by the mutation and shown below.
    onSubmit().catch(() => {});
  };
  const button = (
    <Button type="submit" pending={pending} disabled={disabled}>
      {submitLabel}
    </Button>
  );
  return (
    <form onSubmit={submit} className="grid gap-4">
      {children}
      <FormError error={error} />
      {inline ? <div>{button}</div> : <DialogFooter>{button}</DialogFooter>}
    </form>
  );
}
