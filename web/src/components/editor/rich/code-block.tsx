import { CodeBlockLowlight } from "@tiptap/extension-code-block-lowlight";
import { createRoot } from "react-dom/client";
import { t } from "@/i18n";
import { guessLanguage, highlighter, languages } from "../code-highlight";
import { DiagramPreview, isDiagram } from "../diagram";
import { isIssueList } from "../types";
import { showList } from "./issue-list";

/** Code with a list to choose its language from, and below it the drawing of a diagram. */
export const CodeBlock = CodeBlockLowlight.extend({
  addAttributes() {
    // Kept with the node to write it back the way it was, but not part of the HTML.
    return { ...this.parent?.(), meta: { default: "", rendered: false } };
  },
  addNodeView() {
    return ({ node, editor, getPos }) => {
      let current = node;
      let preview: ReturnType<typeof addPreview> | null = null;
      const dom = document.createElement("div");
      const pre = dom.appendChild(document.createElement("pre"));
      const code = pre.appendChild(document.createElement("code"));
      const tools = dom.appendChild(document.createElement("div"));
      const list = tools.appendChild(document.createElement("button"));
      const select = tools.appendChild(document.createElement("select"));
      const none = new Option("", "");
      dom.className = "code-block";
      tools.className = "code-tools";
      tools.contentEditable = "false";
      pre.spellcheck = false;
      select.setAttribute("aria-label", t("editor.codeLanguage"));
      list.type = "button";
      list.textContent = t("editor.showList");

      const show = () => {
        const language: string = current.attrs.language ?? "";
        if (![...select.options].some((option) => option.value === language)) {
          select.add(new Option(language, language), 1);
        }
        select.value = language;
        // A guess is named here, but only a choice is written into the text.
        const guess = language ? null : guessLanguage(current.textContent);
        const label = guess
          ? t("editor.guessedLanguage", { language: guess })
          : t("editor.plainText");
        if (none.text !== label) none.text = label;
        list.hidden = !(isIssueList(language) && editor.schema.nodes.issueList);

        if (isDiagram(language)) {
          preview ??= addPreview(dom);
          preview.show(current.textContent);
        } else {
          preview?.remove();
          preview = null;
        }
      };
      select.add(none);
      for (const name of languages) select.add(new Option(name, name));
      show();

      list.addEventListener("click", () => {
        const position = getPos();
        if (position !== undefined) showList(editor, position);
      });
      select.addEventListener("change", () => {
        const position = getPos();
        if (position === undefined) return;
        const attrs = { ...current.attrs, language: select.value || null };
        editor.view.dispatch(editor.state.tr.setNodeMarkup(position, undefined, attrs));
        editor.commands.focus();
      });

      return {
        dom,
        contentDOM: code,
        update: (updated) => {
          if (updated.type !== current.type) return false;
          current = updated;
          show();
          return true;
        },
        stopEvent: (event) => tools.contains(event.target as Node),
        ignoreMutation: (mutation) =>
          mutation.type !== "selection" && !code.contains(mutation.target),
        destroy: () => preview?.remove(),
      };
    };
  },
}).configure({ lowlight: highlighter, enableTabIndentation: true, tabSize: 2 });

function addPreview(parent: HTMLElement) {
  const box = parent.appendChild(document.createElement("div"));
  box.className = "diagram-preview";
  box.contentEditable = "false";
  const root = createRoot(box);
  return {
    show: (text: string) => root.render(<DiagramPreview text={text} />),
    remove: () => {
      box.remove();
      // The editor may be changing while React renders, and a root cannot end then.
      setTimeout(() => root.unmount());
    },
  };
}
