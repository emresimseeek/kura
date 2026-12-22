import { type Editor, Extension, InputRule } from "@tiptap/core";
import type { Node } from "@tiptap/pm/model";
import { type EditorState, Plugin } from "@tiptap/pm/state";
import { Decoration, DecorationSet, type EditorView } from "@tiptap/pm/view";
import { t } from "@/i18n";
import { type CalloutKind, calloutKinds } from "../markdown/syntax";

const kindOf = (name: string | undefined) =>
  calloutKinds.find((kind) => kind === name?.toLowerCase()) ?? null;

/** Callouts stand in the text itself or in a folded part. Elsewhere Markdown knows none. */
const canHold = (node: Node | null | undefined) =>
  node?.type.name === "doc" || node?.type.name === "detailsContent";

/** Where the cursor is: in a place for a callout, in a quote that can become one, or neither. */
export function calloutPlace({ selection: { $from } }: EditorState): "free" | "quote" | null {
  if ($from.depth === 0) return null;
  const holder = $from.node(-1);
  if (canHold(holder)) return "free";
  return holder.type.name === "blockquote" && canHold($from.node(-2)) ? "quote" : null;
}

export function setCallout(editor: Editor, range: { from: number; to: number }, kind: CalloutKind) {
  const chain = editor.chain().focus().deleteRange(range);
  if (calloutPlace(editor.state) === "quote") chain.updateAttributes("blockquote", { kind }).run();
  else chain.wrapIn("blockquote", { kind }).run();
}

/** The name above the text, which is a list to choose another kind from. */
function nameList(kind: CalloutKind, view: EditorView, getPos: () => number | undefined) {
  const box = document.createElement("div");
  box.className = "callout-name";
  box.contentEditable = "false";
  const select = box.appendChild(document.createElement("select"));
  select.className = "callout-kind";
  select.setAttribute("aria-label", t("editor.calloutKind"));
  for (const name of calloutKinds) select.add(new Option(t(`editor.callout.${name}`), name));
  select.add(new Option(t("editor.block.quote"), ""));
  select.value = kind;
  select.addEventListener("change", () => {
    const position = getPos();
    if (position === undefined) return;
    const { tr } = view.state;
    view.dispatch(tr.setNodeAttribute(position - 1, "kind", kindOf(select.value)));
    view.focus();
  });
  return box;
}

function decorate(doc: Node): DecorationSet {
  const names: Decoration[] = [];
  const visit = (node: Node, position: number) => {
    if (node.type.name === "details" || node.type.name === "detailsContent") {
      node.forEach((child, offset) => {
        visit(child, position + 1 + offset);
      });
    }
    const kind: CalloutKind | null = node.type.name === "blockquote" ? node.attrs.kind : null;
    if (!kind) return;
    names.push(
      Decoration.widget(position + 1, (view, getPos) => nameList(kind, view, getPos), {
        key: `callout-${kind}`,
        side: -1,
        ignoreSelection: true,
        stopEvent: () => true,
      }),
    );
  };
  doc.forEach(visit);
  return DecorationSet.create(doc, names);
}

/** Quotes that begin with [!NOTE] or another kind, as on GitHub. */
export const Callouts = Extension.create({
  name: "callouts",
  addGlobalAttributes: () => [
    {
      types: ["blockquote"],
      attributes: {
        kind: {
          default: null,
          parseHTML: (element) => kindOf(element.dataset.kind),
          renderHTML: ({ kind }) => (kind ? { "data-kind": kind } : {}),
        },
      },
    },
  ],
  // "[!NOTE]" typed as the first line of a quote, when the line ends.
  addInputRules: () => [
    new InputRule({
      find: new RegExp(`^\\[!(${calloutKinds.join("|")})\\]\\n$`, "i"),
      handler: ({ state, range, match }) => {
        const $end = state.doc.resolve(range.to);
        if (calloutPlace(state) !== "quote" || $end.parent.type.name !== "paragraph") return null;
        if ($end.index(-1) !== 0 || $end.pos !== $end.end() || $end.node(-1).attrs.kind) {
          return null;
        }
        state.tr
          .setNodeAttribute($end.before(-1), "kind", kindOf(match[1]))
          .delete(range.from, range.to);
      },
    }),
  ],
  addProseMirrorPlugins: () => [
    new Plugin<DecorationSet>({
      state: {
        init: (_config, state) => decorate(state.doc),
        apply: (transaction, names) => (transaction.docChanged ? decorate(transaction.doc) : names),
      },
      props: {
        decorations(state) {
          return this.getState(state);
        },
      },
      // Moved into a list or another quote, it is a quote like any other there.
      appendTransaction: (transactions, _old, { doc, tr }) => {
        if (!transactions.some(({ docChanged }) => docChanged)) return null;
        doc.descendants((node, position, parent) => {
          if (node.type.name === "blockquote" && node.attrs.kind && !canHold(parent)) {
            tr.setNodeAttribute(position, "kind", null);
          }
          return !node.isTextblock;
        });
        return tr.docChanged ? tr : null;
      },
    }),
  ],
});
