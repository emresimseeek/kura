import { Extension } from "@tiptap/core";
import type { Node } from "@tiptap/pm/model";
import { Plugin, PluginKey } from "@tiptap/pm/state";
import { Decoration, DecorationSet } from "@tiptap/pm/view";
import { t } from "@/i18n";

function linkButton(onLink: () => void) {
  const button = document.createElement("button");
  button.type = "button";
  button.className = "heading-link";
  button.contentEditable = "false";
  button.title = t("editor.headingLink");
  button.setAttribute("aria-label", button.title);
  button.addEventListener("click", onLink);
  return button;
}

function decorate(doc: Node, onLink: (index: number) => void): DecorationSet {
  const buttons: Decoration[] = [];
  let count = 0;
  const visit = (node: Node, position: number) => {
    if (node.type.name === "details" || node.type.name === "detailsContent") {
      node.forEach((child, offset) => {
        visit(child, position + 1 + offset);
      });
    }
    if (node.type.name !== "heading") return;
    const index = count;
    count += 1;
    if (node.childCount === 0) return;
    const end = position + node.nodeSize - 1;
    buttons.push(
      Decoration.widget(end, () => linkButton(() => onLink(index)), {
        key: `heading-${index}`,
        side: 1,
        ignoreSelection: true,
        stopEvent: () => true,
      }),
    );
  };
  doc.forEach(visit);
  return DecorationSet.create(doc, buttons);
}

const key = new PluginKey<DecorationSet>("headingLinks");

/** A button beside each heading that copies its address. It is no part of the text. */
export const HeadingLinks = Extension.create<{ onLink: (index: number) => void }>({
  name: "headingLinks",
  addOptions: () => ({ onLink: () => {} }),
  addProseMirrorPlugins() {
    const { onLink } = this.options;
    return [
      new Plugin<DecorationSet>({
        key,
        state: {
          init: (_config, state) => decorate(state.doc, onLink),
          apply: (transaction, buttons) =>
            transaction.docChanged ? decorate(transaction.doc, onLink) : buttons,
        },
        props: { decorations: (state) => key.getState(state) },
      }),
    ];
  },
});
