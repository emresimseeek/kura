import { useRef } from "react";

interface FocusProps {
  onOpenAutoFocus?: (event: Event) => void;
  onCloseAutoFocus?: (event: Event) => void;
}

/**
 * Gives the focus back to where it was when a dialog closes. The library does so only for dialogs
 * with a trigger of their own, not for those that a key, a menu or other code opens.
 */
export function useReturnFocus({ onOpenAutoFocus, onCloseAutoFocus }: FocusProps) {
  const before = useRef<Element | null>(null);
  return {
    onOpenAutoFocus: (event: Event) => {
      before.current = document.activeElement;
      onOpenAutoFocus?.(event);
    },
    onCloseAutoFocus: (event: Event) => {
      onCloseAutoFocus?.(event);
      const element = before.current;
      if (event.defaultPrevented || element === document.body) return;
      if (!(element instanceof HTMLElement) || !element.isConnected) return;
      event.preventDefault();
      element.focus({ preventScroll: true });
    },
  };
}
