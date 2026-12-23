import { Extension } from "@tiptap/core";
import type { Node } from "@tiptap/pm/model";
import { type EditorState, Plugin, PluginKey, type Selection } from "@tiptap/pm/state";
import { Decoration, DecorationSet } from "@tiptap/pm/view";

/** A comment in HTML, with its place in the document. */
interface Comment {
  from: number;
  to: number;
  /** It is all that stands in its block, so the block goes with it. */
  block: boolean;
}

function findComments(doc: Node): Comment[] {
  const found: Comment[] = [];
  doc.descendants((node, position) => {
    const block = node.type.name === "rawBlock";
    if (!block && !node.marks.some((mark) => mark.type.name === "rawHtml")) return;
    const text = node.textContent;
    const comments = [...text.matchAll(/<!--[\s\S]*?-->/g)];
    const rest = comments.reduce((left, [comment]) => left.replace(comment, ""), text);
    if (block && comments.length > 0 && rest.trim() === "") {
      found.push({ from: position, to: position + node.nodeSize, block });
      return false;
    }
    for (const { 0: comment, index } of comments) {
      const from = position + (block ? 1 : 0) + index;
      found.push({ from, to: from + comment.length, block: false });
    }
    return !block;
  });
  return found;
}

/** Whether nothing but the edges of blocks lies between two places. */
function touching(doc: Node, from: number, to: number): boolean {
  if (to - from > 20) return false;
  let empty = true;
  if (to > from) {
    doc.nodesBetween(from, to, (node) => {
      if (node.isInline) empty = false;
    });
  }
  return empty;
}

/** Whether a selection is in a comment, goes over it or stands right beside it. */
const isNear = (doc: Node, { from, to }: Selection, comment: Comment) =>
  touching(doc, to, comment.from) && touching(doc, comment.to, from);

interface Comments {
  all: Comment[];
  /** The cursor has a place since somebody chose one, and not only because every editor has one. */
  placed: boolean;
  decorations: DecorationSet;
}

function decorate(state: EditorState, all: Comment[], placed: boolean): Comments {
  const { doc, selection } = state;
  const decorations = all.map((comment) => {
    const near = placed && isNear(doc, selection, comment);
    const look = { class: near ? "html-comment is-near" : "html-comment" };
    return comment.block
      ? Decoration.node(comment.from, comment.to, look)
      : Decoration.inline(comment.from, comment.to, look);
  });
  return { all, placed, decorations: DecorationSet.create(doc, decorations) };
}

const key = new PluginKey<Comments>("comments");

/**
 * Nobody who reads sees a comment in HTML, such as the hints in a form for issues. It stays in the
 * text, and shows when the cursor comes to it, so that nobody deletes one unseen.
 */
export const Comments = Extension.create({
  name: "comments",
  addProseMirrorPlugins: () => [
    new Plugin<Comments>({
      key,
      state: {
        init: (_config, state) => decorate(state, findComments(state.doc), false),
        apply: (transaction, comments, _old, state) => {
          const { docChanged, selectionSet } = transaction;
          if (!docChanged && !selectionSet) return comments;
          const all = docChanged ? findComments(state.doc) : comments.all;
          if (all.length === 0 && comments.all.length === 0 && comments.placed) return comments;
          return decorate(state, all, comments.placed || selectionSet);
        },
      },
      props: { decorations: (state) => key.getState(state)?.decorations },
    }),
  ],
});
