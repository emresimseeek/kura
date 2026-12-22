import { Ellipsis } from "lucide-react";
import type { ReactNode } from "react";
import { IconButton } from "@/components/icon-button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";

/**
 * What can be done with one thing, behind the three dots at the end of its line. For three actions
 * and more; one or two stand in the line as icons. What removes something comes last, after a line.
 */
export function RowMenu({
  label,
  className,
  children,
}: {
  /** Names the thing too, because every line has this button. */
  label: string;
  className?: string;
  /** DropdownMenuItems. */
  children: ReactNode;
}) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <IconButton label={label} className={className}>
          <Ellipsis aria-hidden="true" />
        </IconButton>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-auto min-w-44">
        {children}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
