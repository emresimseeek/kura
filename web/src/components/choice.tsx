import { type ReactNode, useId } from "react";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { cn } from "@/lib/utils";

// The select component has no empty value, so "" travels under this name.
const empty = "__empty__";

interface ChoiceProps<Value extends string> {
  /** Read out by screen readers. Leave it out when a visible label belongs to the id. */
  label?: string;
  describedBy?: string;
  value: Value;
  onChange: (value: Value) => void;
  options: readonly { value: Value; label: ReactNode; disabled?: boolean }[];
  size?: "sm" | "default";
  align?: "start" | "center" | "end";
  className?: string;
  id?: string;
  disabled?: boolean;
}

/** A select for a short list of options. */
export function Choice<Value extends string>({
  label,
  describedBy,
  value,
  onChange,
  options,
  size,
  align = "start",
  className,
  id,
  disabled,
}: ChoiceProps<Value>) {
  return (
    <Select
      value={value || empty}
      onValueChange={(next) => onChange((next === empty ? "" : next) as Value)}
      disabled={disabled}
    >
      <SelectTrigger
        id={id}
        size={size}
        aria-label={label}
        aria-describedby={describedBy}
        className={cn("min-w-0 max-w-full", className)}
      >
        <SelectValue />
      </SelectTrigger>
      <SelectContent position="popper" align={align}>
        {options.map((option) => (
          <SelectItem key={option.value} value={option.value || empty} disabled={option.disabled}>
            {typeof option.label === "string" ? (
              <span className="truncate">{option.label}</span>
            ) : (
              option.label
            )}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

/** The same with a visible label above it. */
export function LabeledChoice<Value extends string>({
  label,
  ...choice
}: ChoiceProps<Value> & { label: string }) {
  const id = useId();
  return (
    <div className="grid gap-2">
      <Label htmlFor={id}>{label}</Label>
      <Choice id={id} className="w-full" {...choice} />
    </div>
  );
}
