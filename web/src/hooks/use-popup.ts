import { useState } from "react";

/** For pickers that something else than their own button opens. */
export interface PopupProps {
  /** Open from the start, without motion. */
  defaultOpen?: boolean;
  onOpenChange?: (open: boolean) => void;
}

export function usePopup({ defaultOpen = false, onOpenChange }: PopupProps) {
  const [open, setOpen] = useState(defaultOpen);
  return {
    open,
    instant: defaultOpen,
    setOpen: (next: boolean) => {
      setOpen(next);
      onOpenChange?.(next);
    },
  };
}
