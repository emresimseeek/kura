import { Calendar } from "@/components/ui/calendar";
import { parseDay } from "@/lib/format";
import { dayPickerProps } from "./day-picker";

/** The month on a phone, with a dot below each day that has work. The chosen day follows below it. */
export function PhoneMonth({
  day,
  ...rest
}: { day: string } & Parameters<typeof dayPickerProps>[0]) {
  return (
    <div className="border-b px-(--gutter)">
      <Calendar
        {...dayPickerProps(rest)}
        mode="single"
        required
        month={parseDay(day)}
        selected={parseDay(day)}
        hideNavigation
        className="w-full p-0 pt-2 pb-3"
        classNames={{
          month_caption: "sr-only",
          month: "w-full",
          weekday: "h-8 flex-1 font-normal text-muted-foreground text-xs leading-8",
          week: "flex w-full",
          // The dot of today stands in its round mark, which stays when another day is chosen.
          day: "relative flex h-11 flex-1 items-center justify-center p-0 [&_button]:size-9 [&_button]:flex-none [&_button]:rounded-full [&[aria-selected=true]:not([data-today])_button]:bg-muted [&[aria-selected=true]:not([data-today])_button]:text-foreground data-today:after:bottom-1.5",
        }}
      />
    </div>
  );
}
