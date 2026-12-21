import { CalendarDays } from "lucide-react";
import { type ReactElement, useState } from "react";
import { enUS, tr } from "react-day-picker/locale";
import { Button } from "@/components/ui/button";
import { Calendar } from "@/components/ui/calendar";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { getLocale, t } from "@/i18n";
import { formatDay, parseDay, toDay } from "@/lib/format";
import { cn } from "@/lib/utils";

interface DatePickerProps {
  /** YYYY-MM-DD, or null for no date. */
  value: string | null;
  onChange: (value: string | null) => void;
  /** What the date means, for example "Due date". Read out by screen readers. */
  label: string;
  placeholder?: string;
  clearable?: boolean;
  disabled?: boolean;
  id?: string;
  /** Replaces the default button. It must accept a ref and click props. */
  trigger?: ReactElement;
  className?: string;
}

export function DatePicker({
  value,
  onChange,
  label,
  placeholder,
  clearable = true,
  disabled,
  id,
  trigger,
  className,
}: DatePickerProps) {
  const [open, setOpen] = useState(false);
  const selected = value ? parseDay(value) : undefined;

  const choose = (next: string | null) => {
    onChange(next);
    setOpen(false);
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        {trigger ?? (
          <Button
            id={id}
            type="button"
            variant="outline"
            disabled={disabled}
            aria-label={value ? `${label}: ${formatDay(value)}` : label}
            className={cn(
              "justify-start font-normal",
              !value && "text-muted-foreground",
              className,
            )}
          >
            <CalendarDays aria-hidden="true" />
            {value ? formatDay(value) : (placeholder ?? t("common.date.pick"))}
          </Button>
        )}
      </PopoverTrigger>
      <PopoverContent align="start" className="w-auto gap-0 p-0" aria-label={label}>
        <Calendar
          mode="single"
          autoFocus
          weekStartsOn={1}
          locale={getLocale() === "tr" ? tr : enUS}
          selected={selected}
          defaultMonth={selected}
          onSelect={(date) => {
            if (date) choose(toDay(date));
            else if (clearable) choose(null);
            else setOpen(false);
          }}
        />
        {clearable && value && (
          <div className="border-t p-1">
            <Button variant="ghost" size="sm" className="w-full" onClick={() => choose(null)}>
              {t("common.date.clear")}
            </Button>
          </div>
        )}
      </PopoverContent>
    </Popover>
  );
}
