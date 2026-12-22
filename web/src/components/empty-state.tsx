import type { LucideIcon } from "lucide-react";
import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

interface EmptyStateProps {
  icon?: LucideIcon;
  title: string;
  /** The title is the h1, where nothing else names the screen. */
  heading?: boolean;
  description?: ReactNode;
  /** Usually one button that fixes the emptiness. */
  action?: ReactNode;
  className?: string;
}

/** Stands in the middle of the area it is alone in. */
export function EmptyState({
  icon: Icon,
  title,
  heading = false,
  description,
  action,
  className,
}: EmptyStateProps) {
  const Title = heading ? "h1" : "p";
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
      <Title className="font-medium">{title}</Title>
      {description && <p className="max-w-sm text-balance text-muted-foreground">{description}</p>}
      {action && <div className="mt-3 flex flex-wrap justify-center gap-2">{action}</div>}
    </div>
  );
}
