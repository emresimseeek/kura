import { DatePicker } from "@/components/date-picker";
import { Label } from "@/components/ui/label";

interface DateFieldProps {
  label: string;
  /** YYYY-MM-DD, or null for no date. */
  value: string | null;
  onChange: (value: string | null) => void;
}

/** A date of a form, with its name above it. */
export function DateField({ label, value, onChange }: DateFieldProps) {
  return (
    <div className="grid gap-2">
      <Label asChild>
        <span aria-hidden="true">{label}</span>
      </Label>
      <DatePicker value={value} onChange={onChange} label={label} className="w-full border-input" />
    </div>
  );
}
