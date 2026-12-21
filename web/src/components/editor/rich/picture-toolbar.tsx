import { PluginKey } from "@tiptap/pm/state";
import { type Editor, useEditorState } from "@tiptap/react";
import type { BubbleMenuProps } from "@tiptap/react/menus";
import { RotateCcw, ZoomIn, ZoomOut } from "lucide-react";
import { useCallback } from "react";
import { IconButton } from "@/components/icon-button";
import { t } from "@/i18n";
import { FloatingBar } from "./floating-bar";
import { scalePicture, selectedPicture, setPictureWidth } from "./picture";

const pictureToolbarKey = new PluginKey("pictureToolbar");

const shouldShow: NonNullable<BubbleMenuProps["shouldShow"]> = ({ element, view, state }) =>
  (view.hasFocus() || element.contains(document.activeElement)) && selectedPicture(state) !== null;

const step = 1.1;

/** The width of the selected picture, for the keyboard and for exact steps. */
export function PictureToolbar({ editor }: { editor: Editor }) {
  const width = useEditorState({
    editor,
    selector: ({ editor }): number | null =>
      selectedPicture(editor.state)?.node.attrs.width ?? null,
  });
  const anchor = useCallback(() => {
    const picture = selectedPicture(editor.state);
    const element = picture && editor.view.nodeDOM(picture.at);
    return element instanceof HTMLElement ? element : null;
  }, [editor]);

  // The focus stays on the button, so it can be pressed again.
  const reset = () => {
    const picture = selectedPicture(editor.state);
    if (picture) setPictureWidth(editor, picture.at, null);
  };
  return (
    <FloatingBar
      editor={editor}
      pluginKey={pictureToolbarKey}
      label={t("editor.imageSize")}
      shouldShow={shouldShow}
      anchor={anchor}
    >
      <IconButton label={t("editor.imageSmaller")} onClick={() => scalePicture(editor, 1 / step)}>
        <ZoomOut aria-hidden="true" />
      </IconButton>
      <IconButton label={t("editor.imageLarger")} onClick={() => scalePicture(editor, step)}>
        <ZoomIn aria-hidden="true" />
      </IconButton>
      <IconButton label={t("editor.imageOriginal")} onClick={reset}>
        <RotateCcw aria-hidden="true" />
      </IconButton>
      <output className="px-1.5 text-muted-foreground text-xs tabular-nums empty:hidden">
        {width && t("editor.imageWidth", { width })}
      </output>
    </FloatingBar>
  );
}
