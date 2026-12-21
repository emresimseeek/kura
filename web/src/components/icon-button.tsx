import type { ComponentProps, ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { Kbd } from "@/components/ui/kbd";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";

interface IconButtonProps extends Omit<ComponentProps<typeof Button>, "aria-label" | "asChild"> {
  /** Names the button for screen readers and in the tooltip. */
  label: string;
  /** A single key from useShortcut, shown in the tooltip, for example "C". */
  shortcut?: string;
  /** The icon. */
  children: ReactNode;
}

/** A button that shows only an icon. The tooltip gives its name and its key. */
export function IconButton({
  label,
  shortcut,
  variant = "ghost",
  size = "icon-sm",
  ...props
}: IconButtonProps) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          type="button"
          variant={variant}
          size={size}
          aria-label={label}
          aria-keyshortcuts={shortcut}
          {...props}
        />
      </TooltipTrigger>
      <TooltipContent>
        {label}
        {shortcut && <Kbd>{shortcut}</Kbd>}
      </TooltipContent>
    </Tooltip>
  );
}
