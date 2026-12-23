import { useEffect } from "react";
import { sayInPlace, useOutdated, useVersionLine } from "@/api/app-build";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

/**
 * Unsaved text is kept by lib/drafts.ts, or the browser asks first where a form keeps none. The
 * address says what is open.
 */
function ReloadButton() {
  return (
    <Button
      variant="outline"
      size="sm"
      // As high as the line for a finger.
      className="relative pointer-coarse:after:absolute pointer-coarse:after:-inset-2"
      onClick={() => window.location.reload()}
    >
      {t("common.update.reload")}
    </Button>
  );
}

/** Stands in place of a screen or a part of it whose file is gone after an update. */
export function NewVersion({ className }: { className?: string }) {
  useEffect(sayInPlace, []);
  return (
    <div
      className={cn(
        "flex grow flex-wrap items-center justify-center gap-3 px-(--gutter) py-12",
        className,
      )}
    >
      <p>{t("common.update.ready")}</p>
      <ReloadButton />
    </div>
  );
}

/**
 * The line at the end of the window, below everything else, while the server has another build than
 * this page. The app gives it the room, see app.tsx.
 */
export function NewVersionLine() {
  const outdated = useOutdated();
  const shown = useVersionLine();
  return (
    <>
      {/* Always there, because only a change in it is read out. */}
      <p aria-live="polite" className="sr-only">
        {outdated && t("common.update.ready")}
      </p>
      {shown && (
        <div
          data-version-line=""
          className="flex h-11 shrink-0 items-center gap-3 border-t bg-sidebar px-4 max-md:justify-between md:border-t-0 md:px-5"
        >
          <p aria-hidden="true">{t("common.update.ready")}</p>
          <ReloadButton />
        </div>
      )}
    </>
  );
}
