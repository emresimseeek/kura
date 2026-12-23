import { Node, type Range } from "@tiptap/core";
import type { Node as Block } from "@tiptap/pm/model";
import {
  type EditorState,
  NodeSelection,
  Plugin,
  TextSelection,
  type Transaction,
} from "@tiptap/pm/state";
import {
  type Editor,
  NodeViewWrapper,
  type ReactNodeViewProps,
  ReactNodeViewRenderer,
  useEditorState,
} from "@tiptap/react";
import { isIssueList, type LiveIssues, mostLiveIssues } from "../types";

const kept = <Value,>(value: Value) => ({ default: value, rendered: false });

/** How many lists stand before a place in the text. */
function listsBefore(doc: Block, end: number): number {
  let count = 0;
  doc.nodesBetween(0, Math.min(end, doc.content.size), (node, position) => {
    if (node.type.name === "issueList" && position < end) count += 1;
    return !node.isTextblock;
  });
  return count;
}

/** A new list in place of a range, with the cursor behind it: a selected list is typed over. */
export function insertList(editor: Editor, range: Range, text: string) {
  editor
    .chain()
    .focus()
    .deleteRange(range)
    .insertContent({ type: "issueList", attrs: { text } })
    .command(({ tr }) => {
      const { selection, doc } = tr;
      if (!(selection instanceof NodeSelection)) return true;
      const end = selection.to;
      const line = doc.type.schema.nodes.paragraph?.create();
      if (line && !doc.nodeAt(end)?.isTextblock) tr.insert(end, line);
      tr.setSelection(TextSelection.near(tr.doc.resolve(end)));
      return true;
    })
    .run();
}

/** The text of a list as code, with the cursor at its end. It becomes a list again when left. */
export function showText(editor: Editor, position: number) {
  const { state, view } = editor;
  const node = state.doc.nodeAt(position);
  const code = state.schema.nodes.codeBlock;
  if (node?.type.name !== "issueList" || !code) return;
  const { text, language, meta } = node.attrs;
  const block = code.create({ language, meta }, text ? state.schema.text(text) : null);
  const tr = state.tr.replaceWith(position, position + node.nodeSize, block);
  tr.setSelection(TextSelection.create(tr.doc, position + 1 + block.content.size));
  view.dispatch(tr.scrollIntoView());
  view.focus();
}

function toList(tr: Transaction, node: Block, position: number) {
  const { language, meta } = node.attrs;
  const list = tr.doc.type.schema.nodes.issueList?.create({
    language,
    meta,
    text: node.textContent,
  });
  if (list) tr.replaceWith(position, position + node.nodeSize, list);
}

/** The list in place of its text, for the button in the block of code. */
export function showList(editor: Editor, position: number) {
  const { state, view } = editor;
  const node = state.doc.nodeAt(position);
  if (!node || !state.schema.nodes.issueList) return;
  const { tr } = state;
  toList(tr, node, position);
  // Behind the list, or the cursor would still be in it.
  tr.setSelection(TextSelection.near(tr.doc.resolve(position + 1)));
  view.dispatch(tr);
  view.focus();
}

/** Blocks with the language "issues" that the cursor is not in. */
function leftLists({ doc, selection, tr }: EditorState): Transaction | null {
  const found: [node: Block, position: number][] = [];
  doc.descendants((node, position) => {
    const outside = selection.to < position || selection.from > position + node.nodeSize;
    if (node.type.name === "codeBlock" && isIssueList(node.attrs.language) && outside) {
      found.push([node, position]);
    }
    return !node.isTextblock;
  });
  // From the end, so that the places before stay as they are.
  for (const [node, position] of found.reverse()) toList(tr, node, position);
  return found.length > 0 ? tr : null;
}

/** A list of issues, which is one thing for the cursor. Its text is only shown on request. */
export const IssueList = Node.create<{ getLive: () => LiveIssues | undefined }>({
  name: "issueList",
  group: "block",
  atom: true,
  addOptions: () => ({ getLive: () => undefined }),
  addAttributes: () => ({
    text: { default: "", rendered: false, parseHTML: (element) => element.textContent },
    language: kept("issues"),
    meta: kept(""),
  }),
  parseHTML: () => [
    { tag: "pre[data-issue-list]", preserveWhitespace: "full" as const, priority: 60 },
  ],
  // Copied into something else, it is code.
  renderHTML: ({ node }) => [
    "pre",
    { "data-issue-list": "" },
    ["code", { class: "language-issues" }, node.attrs.text],
  ],
  addNodeView() {
    const { getLive } = this.options;
    const View = ({ node, editor, getPos, updateAttributes, deleteNode }: ReactNodeViewProps) => {
      const before = useEditorState({
        editor,
        selector: ({ editor }) => listsBefore(editor.state.doc, getPos() ?? 0),
      });
      const live = getLive();
      return (
        <NodeViewWrapper contentEditable={false}>
          {live && (
            <live.Block
              text={node.attrs.text}
              isLive={before < mostLiveIssues}
              edit={{
                change: (text) => updateAttributes({ text }),
                asText: () => {
                  const position = getPos();
                  if (position !== undefined) showText(editor, position);
                },
                remove: () => {
                  deleteNode();
                  editor.view.focus();
                },
              }}
            />
          )}
        </NodeViewWrapper>
      );
    };
    return ReactNodeViewRenderer(View, {
      // Links and buttons work by themselves. A click beside them selects the list.
      stopEvent: ({ event }) =>
        event.target instanceof Element && event.target.closest("a, button") !== null,
    });
  },
  addProseMirrorPlugins: () => [
    new Plugin({
      appendTransaction: (transactions, _old, state) =>
        transactions.some((one) => one.docChanged || one.selectionSet) ? leftLists(state) : null,
    }),
  ],
});
