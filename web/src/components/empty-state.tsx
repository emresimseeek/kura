import type { LucideIcon } from "lucide-react";
import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

interface EmptyStateProps {
  icon?: LucideIcon;
  title: string;
  description?: ReactNode;
  /** Usually one button that fixes the emptiness. */
  action?: ReactNode;
  className?: string;
}

/** Stands in the middle of the area it is alone in. */
export function EmptyState({ icon: Icon, title, description, action, className }: EmptyStateProps) {
  return (
    <div
      className={cn(
        "flex grow flex-col items-center justify-center gap-1 px-(--gutter) py-12 text-center",
        className,
      )}
    >
      {Icon && (
        <Icon aria-hidden="true" className="mb-2 size-6 text-muted-foreground" strokeWidth={1.5} />
      )}
      <p className="font-medium">{title}</p>
      {description && <p className="max-w-sm text-balance text-muted-foreground">{description}</p>}
      {action && <div className="mt-3 flex flex-wrap justify-center gap-2">{action}</div>}
    </div>
  );
}
