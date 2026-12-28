import { X } from "lucide-react";
import type { Label } from "@/api/types";
import { SpinnerIcon } from "@/components/ui/spinner";
import { t } from "@/i18n";
import { colorValue } from "@/lib/colors";
import { cn } from "@/lib/utils";

interface LabelBadgeProps {
  label: Pick<Label, "name" | "color">;
  onRemove?: () => void;
  removePending?: boolean;
  removeDisabled?: boolean;
  className?: string;
}

export function LabelBadge({
  label,
  onRemove,
  removePending = false,
  removeDisabled = false,
  className,
}: LabelBadgeProps) {
  return (
    <span
      className={cn(
        "inline-flex h-5 max-w-40 items-center gap-1.5 rounded-md border px-1.5 text-muted-foreground text-xs",
        className,
      )}
    >
      <ColorDot color={label.color} />
      <span className="truncate">{label.name}</span>
      {onRemove && (
        <button
          type="button"
          data-pending={removePending ? "" : undefined}
          aria-busy={removePending || undefined}
          disabled={removePending || removeDisabled}
          onClick={onRemove}
          aria-label={t("common.label.remove", { name: label.name })}
          className="relative -mr-1 rounded-sm p-0.5 outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring disabled:pointer-events-none not-data-pending:disabled:opacity-50"
        >
          {removePending && (
            <span
              data-slot="pending-mark"
              aria-hidden="true"
              className="pointer-events-none absolute inset-0 flex items-center justify-center"
            >
              <SpinnerIcon className="size-3" />
            </span>
          )}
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
