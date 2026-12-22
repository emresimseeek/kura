import { ChevronDown } from "lucide-react";
import { type ReactNode, useState } from "react";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { t } from "@/i18n";
import { SmallMonth } from "./side";

/** The time on screen, as large as a title. It opens a small month to jump to any day. */
export function PeriodButton({
  children,
  onSelect,
  ...month
}: { children: ReactNode } & Parameters<typeof SmallMonth>[0]) {
  const [open, setOpen] = useState(false);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button
          variant="ghost"
          edge="start"
          title={t("planning.calendar.jump")}
          className="max-w-[calc(100%+9px)] gap-1.5 px-2 text-xl leading-8 [--pull:9px]"
        >
          <span className="min-w-0 truncate" aria-live="polite">
            {children}
          </span>
          <ChevronDown aria-hidden="true" className="text-muted-foreground" />
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-64 p-4" aria-label={t("planning.calendar.jump")}>
        <SmallMonth
          {...month}
          onSelect={(day) => {
            setOpen(false);
            onSelect(day);
          }}
        />
      </PopoverContent>
    </Popover>
  );
}
