import { ChevronLeft, ChevronRight } from "lucide-react";
import { IconButton } from "@/components/icon-button";
import { Button } from "@/components/ui/button";
import { useShortcut } from "@/hooks/use-shortcut";
import { t } from "@/i18n";
import { ariaKeys } from "@/lib/shortcuts";
import { cn } from "@/lib/utils";

interface DateNavProps {
  onPrevious: () => void;
  onToday: () => void;
  onNext: () => void;
  /** What the group is about, and where the arrows go, such as "Previous month". */
  labels: { group: string; previous: string; next: string };
  /** Today is on screen already, so the button for it steps back. */
  todayInView?: boolean;
}

/** Back, today and forward in time as one control, 32 px high. T goes to today too. */
export function DateNav({ onPrevious, onToday, onNext, labels, todayInView }: DateNavProps) {
  useShortcut("showToday", onToday);
  return (
    // biome-ignore lint/a11y/useSemanticElements: a fieldset is for the fields of a form
    <div role="group" aria-label={labels.group} className="flex shrink-0 *:focus-visible:z-10">
      <IconButton
        variant="outline"
        size="icon"
        label={labels.previous}
        className="rounded-r-none"
        onClick={onPrevious}
      >
        <ChevronLeft aria-hidden="true" />
      </IconButton>
      <Button
        variant="outline"
        aria-keyshortcuts={ariaKeys("showToday")}
        className={cn("rounded-none border-x-0 px-3", todayInView && "text-muted-foreground")}
        onClick={onToday}
      >
        {t("planning.today")}
      </Button>
      <IconButton
        variant="outline"
        size="icon"
        label={labels.next}
        className="rounded-l-none"
        onClick={onNext}
      >
        <ChevronRight aria-hidden="true" />
      </IconButton>
    </div>
  );
}
