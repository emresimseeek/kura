import type { Editor, Extensions } from "@tiptap/core";
import { Details, DetailsContent, DetailsSummary } from "@tiptap/extension-details";
import { type EditorState, TextSelection } from "@tiptap/pm/state";
import { t } from "@/i18n";
import { setFold, toggleFold } from "../folds";

/**
 * A part with a label that opens and closes. Opening one changes nothing in the text, so "open"
 * only remembers what is written there.
 */
const Fold = Details.extend({
  // Not a block like the others: only the text itself holds it, see the document in the schema.
  group: "",
  addAttributes: () => ({
    startsOpen: {
      default: false,
      parseHTML: (element) => element.hasAttribute("open"),
      renderHTML: ({ startsOpen }) => (startsOpen ? { open: "" } : {}),
    },
  }),
  addKeyboardShortcuts() {
    const own = this.parent?.() ?? {};
    return {
      ...own,
      // The extension deletes half of a sign that is made of several, such as an emoji.
      Backspace: (props) => {
        const { empty, $from } = props.editor.state.selection;
        if (!empty || $from.parent.type.name !== "detailsSummary" || $from.parentOffset === 0) {
          return own.Backspace?.(props) ?? false;
        }
        const before = $from.parent.textBetween(0, $from.parentOffset);
        const sign = [...new Intl.Segmenter().segment(before)].at(-1)?.segment ?? "";
        return props.editor.commands.deleteRange({ from: $from.pos - sign.length, to: $from.pos });
      },
    };
  },
  addNodeView() {
    const draw = this.parent?.();
    if (!draw) return null;
    return (props) => {
      const { node, editor, getPos } = props;
      const view = draw(props);
      const fold = view.dom as HTMLElement;
      const button = fold.querySelector(":scope > button") as HTMLButtonElement;
      button.contentEditable = "false";
      if (node.attrs.startsOpen) setFold(fold, true);
      // In place of what the extension does, which also puts the cursor into the text. On a phone
      // that would open the keyboard.
      const onClick = (event: Event) => {
        event.stopImmediatePropagation();
        toggleFold(fold);
        const position = getPos();
        const current = position === undefined ? null : editor.state.doc.nodeAt(position);
        if (position === undefined || !current || fold.classList.contains("is-open")) return;
        const { from, to } = editor.state.selection;
        if (from < position || to > position + current.nodeSize) return;
        // The cursor cannot stay in what is hidden.
        const label = position + 1 + (current.firstChild?.nodeSize ?? 2) - 1;
        const { tr } = editor.state;
        editor.view.dispatch(tr.setSelection(TextSelection.create(tr.doc, label)));
      };
      button.addEventListener("click", onClick, { capture: true });
      return Object.assign(view, {
        stopEvent: (event: Event) => button.contains(event.target as Element),
      });
    };
  },
});

export const folds: Extensions = [
  Fold.configure({
    HTMLAttributes: { class: "fold" },
    renderToggleButton: ({ element, isOpen }) => {
      element.setAttribute("aria-label", t("editor.fold"));
      element.setAttribute("aria-expanded", String(isOpen));
    },
  }),
  DetailsSummary.extend({
    // A label is written as it is typed: without marks, lists of people and commands, and in one line.
    code: true,
    marks: "",
    renderHTML({ HTMLAttributes }) {
      return ["summary", { ...HTMLAttributes, "data-placeholder": t("editor.fold") }, 0];
    },
  }),
  // The box around it hides it, so it needs nothing of its own for that.
  DetailsContent.extend({ addNodeView: () => null }),
];

/** Folded parts are not nested, and neither in lists nor in quotes. */
export const foldPlace = ({ selection: { $from } }: EditorState) =>
  $from.depth > 0 && $from.node(-1).type.name === "doc";

/** Puts the paragraph into a folded part, with the cursor in its label. It is open to write in. */
export function addFold(editor: Editor, range: { from: number; to: number }) {
  editor.chain().focus().deleteRange(range).setDetails().run();
  const { $from } = editor.state.selection;
  if ($from.parent.type.name !== "detailsSummary") return;
  const fold = editor.view.nodeDOM($from.before(-1));
  if (fold instanceof Element) setFold(fold, true);
}
