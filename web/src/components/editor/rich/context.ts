import type { QueryClient } from "@tanstack/react-query";
import type { EditorState } from "@tiptap/pm/state";
import type { EditorProps } from "../types";

/** What the extensions need from the component. Read when used, so it is never out of date. */
export interface EditorContext {
  props: EditorProps;
  queryClient: QueryClient;
  /** Opens the link form. False when there is nothing to link. */
  editLink: () => boolean;
}

export type GetContext = () => EditorContext;

/** Inside code, signs such as @ and / are ordinary characters. */
export function isInCode(state: EditorState): boolean {
  const { $from } = state.selection;
  return Boolean($from.parent.type.spec.code) || $from.marks().some((mark) => mark.type.spec.code);
}

/** Lets a person choose files and hands them over. */
export function chooseFiles(onChoose: (files: File[]) => void) {
  const input = document.createElement("input");
  input.type = "file";
  input.multiple = true;
  input.addEventListener("change", () => onChoose([...(input.files ?? [])]));
  input.click();
}

/**
 * Handles Escape before anything else on the page, so a dialog around the editor stays open.
 * The handler returns false to leave the key to the others. Returns a function that stops it.
 */
export function onEscape(handle: () => boolean): () => void {
  const onKeyDown = (event: KeyboardEvent) => {
    if (event.key !== "Escape" || event.isComposing || !handle()) return;
    event.preventDefault();
    event.stopImmediatePropagation();
  };
  window.addEventListener("keydown", onKeyDown, { capture: true });
  return () => window.removeEventListener("keydown", onKeyDown, { capture: true });
}
