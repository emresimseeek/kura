import { CalendarPlus } from "lucide-react";
import { t } from "@/i18n";

/** Stands above the rows while no issue has a date, and says how they get one. */
export function TimelineIntro({ height, writable }: { height: number; writable: boolean }) {
  return (
    <div
      className="flex flex-col items-center justify-center gap-1 border-b bg-background px-(--gutter) text-center"
      style={{ height }}
    >
      <CalendarPlus
        aria-hidden="true"
        className="mb-2 size-6 text-muted-foreground"
        strokeWidth={1.5}
      />
      <p className="font-medium">{t("planning.timeline.introTitle")}</p>
      <p className="max-w-lg text-balance text-muted-foreground">
        {writable ? (
          <>
            <span className="pointer-coarse:hidden">{t("planning.timeline.introPointer")}</span>
            <span className="hidden pointer-coarse:inline">
              {t("planning.timeline.introTouch")}
            </span>
          </>
        ) : (
          t("planning.timeline.introReader")
        )}
      </p>
    </div>
  );
}
