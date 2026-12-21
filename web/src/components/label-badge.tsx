import { X } from "lucide-react";
import type { Label } from "@/api/types";
import { t } from "@/i18n";
import { colorValue } from "@/lib/colors";
import { cn } from "@/lib/utils";

interface LabelBadgeProps {
  label: Pick<Label, "name" | "color">;
  onRemove?: () => void;
  className?: string;
}

export function LabelBadge({ label, onRemove, className }: LabelBadgeProps) {
  return (
    <span
      className={cn(
        "inline-flex h-5 max-w-40 items-center gap-1.5 rounded-full border px-2 text-muted-foreground text-xs",
        className,
      )}
    >
      <ColorDot color={label.color} />
      <span className="truncate">{label.name}</span>
      {onRemove && (
        <button
          type="button"
          onClick={onRemove}
          aria-label={t("common.label.remove", { name: label.name })}
          className="-mr-1 rounded-full p-0.5 outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
        >
          <X aria-hidden="true" className="size-3" />
        </button>
      )}
    </span>
  );
}

export function ColorDot({ color, className }: { color: string; className?: string }) {
  return (
    <span
      aria-hidden="true"
      className={cn("size-2 shrink-0 rounded-full", className)}
      style={{ backgroundColor: colorValue(color) }}
    />
  );
}
