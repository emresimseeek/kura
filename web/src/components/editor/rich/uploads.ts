import { type Editor, Extension } from "@tiptap/core";
import type { Node, Schema } from "@tiptap/pm/model";
import { type EditorState, Plugin, PluginKey } from "@tiptap/pm/state";
import { Decoration, DecorationSet } from "@tiptap/pm/view";
import { toast } from "sonner";
import { t } from "@/i18n";
import { errorMessage } from "@/lib/errors";
import { pictureTypes } from "@/lib/files";
import type { GetContext } from "./context";

type Change = { add: { id: string; name: string; at: number }[] } | { remove: string };

const uploadsKey = new PluginKey<DecorationSet>("uploads");

/** Takes pasted and dropped files, and marks where each will appear while it is on its way. */
export const Uploads = Extension.create<{ getContext: GetContext | null }>({
  name: "uploads",
  // Before the links and tables, which look at what is pasted as well.
  priority: 1000,
  addOptions: () => ({ getContext: null }),
  addProseMirrorPlugins() {
    const { editor } = this;
    const { getContext } = this.options;
    const take = (files: File[], at?: number) => {
      if (getContext) void uploadFiles(editor, getContext, files, at);
      // Without a place to store it, the browser would leave the page to open the file.
      return true;
    };

    return [
      new Plugin<DecorationSet>({
        key: uploadsKey,
        state: {
          init: () => DecorationSet.empty,
          apply: (transaction, before) => {
            const uploads = before.map(transaction.mapping, transaction.doc);
            const change: Change | undefined = transaction.getMeta(uploadsKey);
            if (!change) return uploads;
            if ("remove" in change) return uploads.remove(find(uploads, change.remove));
            const added = change.add.map(({ id, name, at }) =>
              Decoration.widget(at, () => placeholder(name), { id, key: id, side: 1 }),
            );
            return uploads.add(transaction.doc, added);
          },
        },
        props: {
          decorations: (state) => uploadsKey.getState(state),
          handlePaste: (_view, { clipboardData }) => {
            const files = [...(clipboardData?.files ?? [])];
            // Office programs add a picture of the text they copy.
            const isText =
              clipboardData?.types.includes("text/html") &&
              clipboardData.getData("text/plain").trim();
            return files.length > 0 && !isText && take(files);
          },
          handleDrop: (view, event, _slice, moved) => {
            const files = [...(event.dataTransfer?.files ?? [])];
            if (moved || files.length === 0) return false;
            return take(files, view.posAtCoords({ left: event.clientX, top: event.clientY })?.pos);
          },
        },
      }),
    ];
  },
});

const find = (uploads: DecorationSet, id: string) =>
  uploads.find(undefined, undefined, (spec) => spec.id === id);

function placeholder(name: string): HTMLElement {
  const element = document.createElement("span");
  element.className = "upload";
  element.contentEditable = "false";
  element.setAttribute("role", "status");
  element.textContent = t("editor.uploading", { name });
  return element;
}

export function isUploading(state: EditorState): boolean {
  return (uploadsKey.getState(state)?.find().length ?? 0) > 0;
}

/** Stores files one after the other, so they appear in the order they were given. */
export async function uploadFiles(
  editor: Editor,
  getContext: GetContext,
  files: File[],
  at = editor.state.selection.to,
) {
  if (!getContext().props.onUpload || files.length === 0) return;
  const uploads = files.map((file) => ({ id: crypto.randomUUID(), name: file.name, at, file }));
  const add = uploads.map(({ id, name }) => ({ id, name, at }));
  editor.view.dispatch(editor.state.tr.setMeta(uploadsKey, { add } satisfies Change));

  for (const { id, file } of uploads) {
    try {
      const stored = await getContext().props.onUpload?.(file);
      if (editor.isDestroyed) return;
      if (stored) insertFile(editor, id, stored, pictureTypes.test(file.type));
    } catch (error) {
      if (editor.isDestroyed) return;
      toast.error(t("editor.uploadFailed", { name: file.name }), {
        description: errorMessage(error),
        action: {
          label: t("common.retry"),
          onClick: () => {
            if (!editor.isDestroyed) void uploadFiles(editor, getContext, [file]);
          },
        },
      });
    }
    editor.view.dispatch(editor.state.tr.setMeta(uploadsKey, { remove: id } satisfies Change));
  }
}

function pictureNode(schema: Schema, file: { url: string; name: string }): Node {
  return schema.node("image", { src: file.url, alt: file.name });
}

/** Puts a file into the text at a place, in a paragraph of its own where no words take it. */
function insertNode(editor: Editor, at: number, node: Node) {
  const { state } = editor;
  const { schema, tr } = state;
  const $at = state.doc.resolve(at);
  if ($at.parent.inlineContent && !$at.parent.type.spec.code) {
    tr.insert(at, node);
  } else {
    const between = $at.parent.isTextblock ? $at.after() : at;
    tr.insert(between, schema.node("paragraph", null, node));
  }
  editor.view.dispatch(tr);
}

/** Puts a picture that is stored already into the text at a place. */
export function insertPicture(editor: Editor, file: { url: string; name: string }, at: number) {
  insertNode(editor, at, pictureNode(editor.state.schema, file));
}

function insertFile(
  editor: Editor,
  id: string,
  file: { url: string; name: string },
  picture: boolean,
) {
  const state = editor.state;
  const at = find(uploadsKey.getState(state) ?? DecorationSet.empty, id)[0]?.from;
  // Someone deleted the place it was meant for.
  if (at === undefined) return;
  const node: Node = picture
    ? pictureNode(state.schema, file)
    : state.schema.text(file.name || file.url, [state.schema.mark("link", { href: file.url })]);
  insertNode(editor, at, node);
}
