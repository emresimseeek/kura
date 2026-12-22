import type { ComponentProps } from "react";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";

/** The button of a picker in a form. Shows "None" while nothing is chosen. */
export function ChoiceButton({
  label,
  text,
  children,
  ...props
}: { label: string; text: string | undefined } & Omit<
  ComponentProps<typeof Button>,
  "aria-label"
>) {
  const shown = text ?? t("common.none");
  return (
    <Button
      type="button"
      variant="outline"
      aria-label={`${label}: ${shown}`}
      className={`w-full min-w-0 justify-start border-input font-normal ${text ? "" : "text-muted-foreground"}`}
      {...props}
    >
      {children}
      <span className="truncate">{shown}</span>
    </Button>
  );
}
