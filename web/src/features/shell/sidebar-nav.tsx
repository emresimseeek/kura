import type { ReactNode } from "react";
import { ScrollArea } from "@/components/ui/scroll-area";
import { cn } from "@/lib/utils";

/**
 * The part of a sidebar that scrolls. Rows stand 12 px from both sides with their text 8 px further
 * in, and the scroll bar lies in the free room beside them, so it neither moves nor covers them.
 */
export function SidebarNav({
  label,
  className,
  children,
}: {
  label: string;
  className?: string;
  children: ReactNode;
}) {
  return (
    <nav aria-label={label} className="flex min-h-0 flex-1 flex-col">
      <ScrollArea className="min-h-0 flex-1">
        <div className={cn("px-3 pt-2 pb-6 [--gutter:0.5rem]", className)}>{children}</div>
      </ScrollArea>
    </nav>
  );
}
