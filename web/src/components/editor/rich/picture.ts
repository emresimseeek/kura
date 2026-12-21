import type { NodeViewRenderer } from "@tiptap/core";
import type { Node } from "@tiptap/pm/model";
import { type EditorState, NodeSelection } from "@tiptap/pm/state";
import type { Editor } from "@tiptap/react";
import { isOwnPath } from "../references";
import { onEscape } from "./context";

const narrowest = 32;

/** The selected picture, if it is one that can be shown and so has a width. */
export function selectedPicture({ selection }: EditorState): { at: number; node: Node } | null {
  if (!(selection instanceof NodeSelection) || selection.node.type.name !== "image") return null;
  return isOwnPath(selection.node.attrs.src ?? "")
    ? { at: selection.from, node: selection.node }
    : null;
}

/** Sets the width and leaves the picture selected. Without a width it has its own size. */
export function setPictureWidth(editor: Editor, at: number, width: number | null) {
  const { tr } = editor.state;
  if (tr.doc.nodeAt(at)?.type.name !== "image") return;
  tr.setNodeAttribute(at, "width", width);
  editor.view.dispatch(tr.setSelection(NodeSelection.create(tr.doc, at)));
}

/** Makes the selected picture smaller or larger than it is on the screen. */
export function scalePicture(editor: Editor, factor: number) {
  const picture = selectedPicture(editor.state);
  const frame = picture && editor.view.nodeDOM(picture.at);
  const image = frame instanceof HTMLElement ? frame.querySelector("img") : null;
  if (!picture || !image?.offsetWidth) return;
  setPictureWidth(editor, picture.at, clampWidth(image.offsetWidth * factor, image));
}

/** Keeps a width between the smallest one and the room there is. A table grows with its pictures. */
function clampWidth(width: number, image: HTMLElement): number {
  const around = image.closest(".tableWrapper") ?? image.closest("p, [data-level]");
  const room = Math.max(narrowest, around?.clientWidth ?? image.offsetWidth);
  return Math.round(Math.min(Math.max(width, narrowest), room));
}

/**
 * A picture with handles to change its width. The height follows. Pictures from other places are
 * not loaded, only named.
 */
export const pictureView: NodeViewRenderer = ({ node, editor, getPos }) => {
  const { src, alt, title } = node.attrs;
  const isSame = (updated: Node) =>
    updated.type === node.type &&
    ["src", "alt", "title"].every((name) => updated.attrs[name] === node.attrs[name]);

  const frame = document.createElement("span");
  if (!isOwnPath(src ?? "")) {
    frame.className = "external-image";
    frame.title = title ?? src ?? "";
    frame.textContent = alt || src;
    return { dom: frame, update: isSame };
  }

  let current = node;
  /** Ends the change that is under way without keeping it. */
  let cancel: (() => void) | null = null;
  frame.className = "picture";
  const image = frame.appendChild(document.createElement("img"));
  image.alt = alt ?? "";
  image.src = src;
  if (title) image.title = title;

  const show = (width: number | null) => {
    if (width) image.setAttribute("width", String(width));
    else image.removeAttribute("width");
  };
  show(current.attrs.width);

  const start = (event: PointerEvent) => {
    const handle = event.currentTarget;
    const before = image.offsetWidth;
    if (event.button !== 0 || !before || !(handle instanceof HTMLElement)) return;
    cancel?.();
    handle.setPointerCapture(event.pointerId);
    let width = before;

    const end = (keep: boolean) => {
      listening.abort();
      stopEscape();
      cancel = null;
      const at = getPos();
      if (keep && width !== before && at !== undefined) setPictureWidth(editor, at, width);
      else show(current.attrs.width);
      if (keep) editor.view.focus();
    };
    cancel = () => end(false);
    const stopEscape = onEscape(() => {
      end(false);
      return true;
    });
    const listening = new AbortController();
    const { signal } = listening;
    const move = ({ clientX }: PointerEvent) => {
      width = clampWidth(before + clientX - event.clientX, image);
      show(width);
    };
    handle.addEventListener("pointermove", move, { signal });
    handle.addEventListener("pointerup", () => end(true), { signal });
    handle.addEventListener("pointercancel", () => end(false), { signal });
  };

  const handles = ["side", "corner"].map((place) => {
    const handle = frame.appendChild(document.createElement("span"));
    handle.className = `picture-handle picture-${place}`;
    handle.addEventListener("pointerdown", start);
    // Otherwise the browser would drag the whole picture away.
    handle.addEventListener("mousedown", (event) => event.preventDefault());
    return handle;
  });

  return {
    dom: frame,
    update: (updated) => {
      if (!isSame(updated)) return false;
      current = updated;
      if (!cancel) show(current.attrs.width);
      return true;
    },
    stopEvent: ({ target }) => handles.some((handle) => handle === target),
    ignoreMutation: (mutation) => mutation.type !== "selection",
    destroy: () => cancel?.(),
  };
};
