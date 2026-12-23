import { useQuery } from "@tanstack/react-query";
import { addDays, startOfWeek } from "date-fns";
import { CalendarDays } from "lucide-react";
import type { ReactElement } from "react";
import { enUS, tr } from "react-day-picker/locale";
import { accountQuery } from "@/api/account";
import { Button } from "@/components/ui/button";
import { Calendar } from "@/components/ui/calendar";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { type PopupProps, usePopup } from "@/hooks/use-popup";
import { useWeekStart } from "@/hooks/use-week-start";
import { getLocale, t } from "@/i18n";
import { formatDay, parseDay, toDay, today } from "@/lib/format";
import { cn } from "@/lib/utils";

interface DatePickerProps extends PopupProps {
  /** YYYY-MM-DD, or null for no date. */
  value: string | null;
  onChange: (value: string | null) => void;
  /** What the date means, for example "Due date". Read out by screen readers. */
  label: string;
  placeholder?: string;
  clearable?: boolean;
  /** The first and last day that can be chosen. */
  min?: string;
  max?: string;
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
  min,
  max,
  disabled,
  id,
  trigger,
  className,
  ...popup
}: DatePickerProps) {
  const { open, setOpen, instant } = usePopup(popup);
  const selected = value ? parseDay(value) : undefined;
  const weekStartsOn = useWeekStart();
  const timeZone = useQuery(accountQuery).data?.time_zone;
  const day = timeZone ? today(timeZone) : toDay(new Date());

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
      <PopoverContent
        align="start"
        instant={instant}
        // On a phone the short ways stay in view above the calendar, which scrolls when it has to.
        className="gap-0 p-0 max-sm:w-72 max-sm:scroll-pt-28 sm:w-auto sm:flex-row"
        aria-label={label}
      >
        <Calendar
          mode="single"
          className="max-sm:order-last max-sm:w-full"
          classNames={{
            month: "flex w-full flex-col gap-4 max-sm:gap-2",
            week: "mt-2 flex w-full max-sm:mt-1",
          }}
          autoFocus
          weekStartsOn={weekStartsOn}
          locale={getLocale() === "tr" ? tr : enUS}
          today={parseDay(day)}
          selected={selected}
          defaultMonth={selected}
          disabled={[
            ...(min ? [{ before: parseDay(min) }] : []),
            ...(max ? [{ after: parseDay(max) }] : []),
          ]}
          // Choosing the same day again keeps it. "No date" removes it.
          required
          onSelect={(date) => choose(toDay(date))}
        />
        <QuickDates
          day={day}
          weekStartsOn={weekStartsOn}
          value={value}
          clearable={clearable}
          onChoose={choose}
        />
      </PopoverContent>
    </Popover>
  );
}

/** The dates people pick most, each with the day it stands for. */
function QuickDates({
  day,
  weekStartsOn,
  value,
  clearable,
  onChoose,
}: {
  /** Today as YYYY-MM-DD. */
  day: string;
  weekStartsOn: 0 | 1 | 6;
  value: string | null;
  clearable: boolean;
  onChoose: (value: string | null) => void;
}) {
  const now = parseDay(day);
  const options = [
    { label: t("common.date.today"), date: now },
    { label: t("common.date.tomorrow"), date: addDays(now, 1) },
    // The coming Saturday, or today when it is one.
    { label: t("common.date.weekend"), date: addDays(now, 6 - now.getDay()) },
    { label: t("common.date.nextWeek"), date: addDays(startOfWeek(now, { weekStartsOn }), 7) },
    { label: t("common.date.twoWeeks"), date: addDays(now, 14) },
  ];
  return (
    <div className="sticky top-0 z-20 grid grid-cols-2 gap-0.5 border-b bg-popover p-2 sm:static sm:flex sm:min-w-44 sm:flex-col sm:border-b-0 sm:border-l">
      {options.map((option) => {
        const next = toDay(option.date);
        return (
          <Button
            key={option.label}
            type="button"
            variant="ghost"
            size="sm"
            aria-pressed={next === value}
            className="justify-between gap-2 font-normal aria-pressed:chosen"
            onClick={() => onChoose(next)}
          >
            {option.label}
            <span className="text-muted-foreground text-xs tabular-nums">
              {option.date.toLocaleDateString(getLocale(), { weekday: "short" })}
            </span>
          </Button>
        );
      })}
      {clearable && (
        <Button
          type="button"
          variant="ghost"
          size="sm"
          className="justify-start font-normal"
          onClick={() => onChoose(null)}
        >
          {t("common.date.none")}
        </Button>
      )}
    </div>
  );
}
