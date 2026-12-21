import type { ComponentProps, ReactNode } from "react";
import { ShortcutKeys } from "@/components/shortcut-keys";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { ariaKeys, type ShortcutId } from "@/lib/shortcuts";

interface IconButtonProps extends Omit<ComponentProps<typeof Button>, "aria-label" | "asChild"> {
  /** Names the button for screen readers and in the tooltip. */
  label: string;
  /** Does the same as the button. The tooltip shows its keys. */
  shortcut?: ShortcutId;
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
          aria-keyshortcuts={shortcut && ariaKeys(shortcut)}
          {...props}
        />
      </TooltipTrigger>
      <TooltipContent>
        {label}
        {shortcut && <ShortcutKeys id={shortcut} decorative />}
      </TooltipContent>
    </Tooltip>
  );
}
