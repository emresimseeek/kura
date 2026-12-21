import type { PluginKey } from "@tiptap/pm/state";
import type { Editor } from "@tiptap/react";
import { BubbleMenu, type BubbleMenuProps } from "@tiptap/react/menus";
import { type KeyboardEvent, type ReactNode, useEffect, useRef, useState } from "react";
import { onEscape } from "./context";

type ShowProps = Parameters<NonNullable<BubbleMenuProps["shouldShow"]>>[0];

interface FloatingBarProps {
  editor: Editor;
  pluginKey: PluginKey;
  label: string;
  /** This and the next one must not change between renders. */
  shouldShow: NonNullable<BubbleMenuProps["shouldShow"]>;
  /** What it stands next to. The selected text by default. */
  anchor?: () => HTMLElement | null;
  atStart?: boolean;
  onHide?: () => void;
  children: ReactNode;
}

/** For shouldShow: the focus is in the text, in the bar, or in a menu that the bar opened. */
export const isInUse = ({ view, element }: Pick<ShowProps, "view" | "element">) =>
  view.hasFocus() ||
  element.contains(document.activeElement) ||
  element.querySelector("[aria-expanded='true']") !== null;

const steps: Record<string, number> = { ArrowRight: 1, ArrowLeft: -1 };

/** A toolbar next to the text. Alt+F10 moves the focus into it, Escape back to the text. */
export function FloatingBar(props: FloatingBarProps) {
  const { editor, pluginKey, label, shouldShow, anchor, atStart, onHide, children } = props;
  const container = useRef<HTMLDivElement>(null);
  const [options] = useState(() => ({
    placement: atStart ? ("top-start" as const) : ("top" as const),
    offset: 6,
    flip: { padding: 8 },
    shift: { padding: 8 },
    // Its buttons take the focus, not the box around them.
    onShow: () => container.current?.removeAttribute("tabindex"),
    onHide,
  }));

  useEffect(() => {
    const hideOutside = ({ target }: Event) => {
      if (!(target instanceof Element) || !container.current?.isConnected) return;
      const inside = container.current.contains(target) || editor.view.dom.contains(target);
      // The menus of the bar are at the end of the page.
      if (inside || target.closest("[data-radix-popper-content-wrapper]")) return;
      editor.view.dispatch(editor.state.tr.setMeta(pluginKey, "hide"));
    };
    document.addEventListener("pointerdown", hideOutside, true);
    document.addEventListener("focusin", hideOutside);
    const stopEscape = onEscape(() => {
      const { activeElement } = document;
      // A field in the bar has its own meaning for the key.
      if (
        !container.current?.contains(activeElement) ||
        activeElement instanceof HTMLInputElement
      ) {
        return false;
      }
      editor.commands.focus();
      return true;
    });
    return () => {
      stopEscape();
      document.removeEventListener("pointerdown", hideOutside, true);
      document.removeEventListener("focusin", hideOutside);
    };
  }, [editor, pluginKey]);

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const step = steps[event.key];
    if (!step || event.target instanceof HTMLInputElement) return;
    const items = [...event.currentTarget.querySelectorAll<HTMLElement>("button, a")];
    const index = items.indexOf(event.target as HTMLElement);
    if (index < 0) return;
    event.preventDefault();
    items[(index + step + items.length) % items.length]?.focus();
  };

  return (
    <BubbleMenu
      ref={container}
      editor={editor}
      pluginKey={pluginKey}
      updateDelay={100}
      shouldShow={shouldShow}
      getReferencedVirtualElement={anchor}
      options={options}
      className="z-40"
    >
      <div
        role="toolbar"
        aria-label={label}
        onKeyDown={onKeyDown}
        // The bar stays for the focus that leaves the text after a press on it, but a menu takes
        // the focus before that press arrives, and would then open next to nothing.
        onPointerDownCapture={() => container.current?.dispatchEvent(new MouseEvent("mousedown"))}
        // The text keeps its selection when a button is pressed.
        onMouseDown={(event) => {
          if (!(event.target instanceof HTMLInputElement)) event.preventDefault();
        }}
        className="flex max-w-[calc(100vw-1rem)] items-center gap-0.5 rounded-lg bg-popover p-1 text-popover-foreground text-sm shadow-md ring-1 ring-foreground/10"
      >
        {children}
      </div>
    </BubbleMenu>
  );
}

/** Moves the focus to the first button of the bar that is shown. */
export function focusBar(editor: Editor): boolean {
  const bar = editor.view.dom.parentElement?.querySelector("[role='toolbar'] button");
  if (!(bar instanceof HTMLElement)) return false;
  bar.focus();
  return true;
}
