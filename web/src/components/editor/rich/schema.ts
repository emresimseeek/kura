import {
  type Extensions,
  InputRule,
  type InputRuleMatch,
  Mark,
  markInputRule,
  mergeAttributes,
  Node,
  textblockTypeInputRule,
} from "@tiptap/core";
import { CodeBlockLowlight } from "@tiptap/extension-code-block-lowlight";
import { Image } from "@tiptap/extension-image";
import { BulletList, ListItem, OrderedList, TaskItem, TaskList } from "@tiptap/extension-list";
import { Table, TableCell, TableHeader, TableRow } from "@tiptap/extension-table";
import { Placeholder, Selection } from "@tiptap/extensions";
import StarterKit from "@tiptap/starter-kit";
import { t } from "@/i18n";
import { highlighter, languages } from "../code-highlight";
import { isOwnPath, isSafeHref } from "../references";
import { pictureView } from "./picture";

/** Kept with the node to write it back the way it was, but not part of the HTML. */
const kept = <Value>(value: Value) => ({ default: value, rendered: false });

/** One level lower than written, because the screen already has its h1. */
const Heading = Node.create({
  name: "heading",
  group: "block",
  content: "inline*",
  defining: true,
  addAttributes: () => ({
    level: {
      default: 1,
      parseHTML: (element) =>
        Number(element.dataset.level) || Number(element.tagName.slice(1)) || 1,
      renderHTML: ({ level }) => ({ "data-level": level }),
    },
  }),
  parseHTML: () => [{ tag: "h1, h2, h3, h4, h5, h6" }],
  renderHTML: ({ node, HTMLAttributes }) => [
    `h${Math.min(node.attrs.level + 1, 6)}`,
    HTMLAttributes,
    0,
  ],
  addInputRules() {
    return [
      textblockTypeInputRule({
        find: /^(#{1,6})\s$/,
        type: this.type,
        getAttributes: (match) => ({ level: match[1]?.length ?? 1 }),
      }),
    ];
  },
  addKeyboardShortcuts() {
    const toggle = (level: number) => () =>
      this.editor.commands.toggleNode("heading", "paragraph", { level });
    return { "Mod-Alt-1": toggle(1), "Mod-Alt-2": toggle(2), "Mod-Alt-3": toggle(3) };
  },
});

const HardBreak = Node.create({
  name: "hardBreak",
  group: "inline",
  inline: true,
  selectable: false,
  linebreakReplacement: true,
  addAttributes: () => ({ markup: kept("\\\n") }),
  parseHTML: () => [{ tag: "br" }],
  renderHTML: () => ["br"],
  renderText: () => "\n",
  addKeyboardShortcuts() {
    return {
      "Shift-Enter": () =>
        this.editor.commands.first(({ commands }) => [
          () => commands.exitCode(),
          () => commands.insertContent({ type: "hardBreak" }),
        ]),
    };
  },
});

function codeInput(text: string): InputRuleMatch | null {
  const match = /`([^`]+)`$/.exec(text);
  if (!match || text[match.index - 1] === "`") return null;
  return { index: match.index, text: match[0], replaceWith: match[1] };
}

/** Unlike the one in the kit, it goes together with links and bold text. */
const Code = Mark.create({
  name: "code",
  code: true,
  excludes: "",
  exitable: true,
  parseHTML: () => [{ tag: "code" }],
  renderHTML: () => ["code", 0],
  addInputRules() {
    return [markInputRule({ find: codeInput, type: this.type })];
  },
  addKeyboardShortcuts() {
    return { "Mod-e": () => this.editor.commands.toggleMark("code") };
  },
});

/** Only the tag counts, as in Markdown. Pasted links often carry the same line as a style. */
const Underline = Mark.create({
  name: "underline",
  parseHTML: () => [{ tag: "u" }],
  renderHTML: () => ["u", 0],
  addKeyboardShortcuts() {
    return { "Mod-u": () => this.editor.commands.toggleMark("underline") };
  },
});

/** A tag inside a line, shown and saved as it was written. */
const RawHtml = Mark.create({
  name: "rawHtml",
  code: true,
  excludes: "",
  inclusive: false,
  parseHTML: () => [{ tag: "span[data-raw-html]" }],
  renderHTML: () => ["span", { "data-raw-html": "", class: "raw-html" }, 0],
});

/** Markdown without a visual form, such as an HTML block. It can be edited as text. */
const RawBlock = Node.create({
  name: "rawBlock",
  group: "block",
  content: "text*",
  marks: "",
  code: true,
  defining: true,
  parseHTML: () => [{ tag: "pre[data-raw-html]", preserveWhitespace: "full", priority: 60 }],
  renderHTML: () => ["pre", { "data-raw-html": "", class: "raw-html" }, 0],
});

const Mention = Node.create({
  name: "mention",
  group: "inline",
  inline: true,
  atom: true,
  addAttributes: () => ({
    id: { default: "", parseHTML: (element) => element.dataset.user, rendered: false },
    label: {
      default: "",
      parseHTML: (element) => element.textContent?.replace(/^@/, ""),
      rendered: false,
    },
  }),
  parseHTML: () => [{ tag: "a[data-user]", priority: 60 }],
  renderHTML: ({ node }) => [
    "a",
    { "data-user": node.attrs.id, href: `/u/${node.attrs.id}`, class: "mention" },
    `@${node.attrs.label}`,
  ],
  renderText: ({ node }) => `@${node.attrs.label}`,
});

/** The server only allows its own files as pictures. Others are named instead. */
const Picture = Image.extend({
  addAttributes: () => ({
    src: {
      default: null,
      parseHTML: (element) => element.getAttribute("data-src") ?? element.getAttribute("src"),
    },
    alt: {
      default: null,
      parseHTML: (element) => element.getAttribute("alt") ?? element.textContent,
    },
    title: { default: null },
    width: {
      default: null,
      parseHTML: (element) => {
        const width = Number(element.getAttribute("width"));
        const isWidth = Number.isInteger(width) && width >= 10 && width < 10_000;
        return isWidth && isOwnPath(element.getAttribute("src") ?? "") ? width : null;
      },
    },
  }),
  parseHTML: () => [{ tag: 'img[src]:not([src^="data:"])' }, { tag: "span[data-src]" }],
  renderHTML({ HTMLAttributes }) {
    const { src, alt, title } = HTMLAttributes;
    if (isOwnPath(src ?? "")) return ["img", mergeAttributes(HTMLAttributes, { alt: alt ?? "" })];
    return ["span", { "data-src": src, title: title ?? src, class: "external-image" }, alt || src];
  },
  addNodeView: () => pictureView,
});

const Bullets = BulletList.extend({
  addAttributes: () => ({ marker: kept("-"), tight: kept(true) }),
});

const Numbers = OrderedList.extend({
  addAttributes() {
    return { ...this.parent?.(), marker: kept("."), tight: kept(true) };
  },
  // Pasted text is read as Markdown for every kind of block, not only for numbered lists.
  addProseMirrorPlugins: () => [],
});

/** A list with at least one checkbox. The items without one keep their bullet or number. */
const Tasks = TaskList.extend({
  addAttributes: () => ({
    ordered: {
      default: false,
      parseHTML: (element) => element.tagName === "OL",
      rendered: false,
    },
    start: { default: 1, parseHTML: (element) => Number(element.getAttribute("start")) || 1 },
    marker: kept(null),
    tight: kept(true),
  }),
  parseHTML: () => [
    { tag: 'ul[data-type="taskList"]', priority: 51 },
    { tag: 'ol[data-type="taskList"]', priority: 51 },
  ],
  renderHTML: ({ node }) =>
    node.attrs.ordered
      ? ["ol", { "data-type": "taskList", start: node.attrs.start }, 0]
      : ["ul", { "data-type": "taskList" }, 0],
});

const Task = TaskItem.extend({
  content: "block+",
  addAttributes: () => ({
    checked: {
      default: false,
      keepOnSplit: false,
      parseHTML: ({ dataset }) => (dataset.checked === "null" ? null : dataset.checked === "true"),
      renderHTML: ({ checked }) => ({ "data-checked": String(checked) }),
    },
  }),
  addInputRules() {
    return [
      new InputRule({
        find: /^\s*\[([ xX])?\]\s$/,
        handler: ({ state, range, match, chain }) => {
          if (state.doc.resolve(range.from).parent.type.name !== "paragraph") return null;
          // Typed after "- ", it turns the new bullet into a task instead of nesting a list in it.
          chain()
            .deleteRange(range)
            .toggleTaskList()
            .updateAttributes("taskItem", { checked: (match[1] ?? " ") !== " " })
            .run();
        },
      }),
    ];
  },
});

/** Cells hold lines of text, which is all a Markdown table can. */
const cellContent = { content: "paragraph+" };

const CodeBlock = CodeBlockLowlight.extend({
  addAttributes() {
    return { ...this.parent?.(), meta: kept("") };
  },
  addNodeView() {
    return ({ node, editor, getPos }) => {
      let current = node;
      const dom = document.createElement("div");
      const pre = dom.appendChild(document.createElement("pre"));
      const code = pre.appendChild(document.createElement("code"));
      const tools = dom.appendChild(document.createElement("div"));
      const select = tools.appendChild(document.createElement("select"));
      dom.className = "code-block";
      tools.className = "code-tools";
      tools.contentEditable = "false";
      pre.spellcheck = false;
      select.setAttribute("aria-label", t("editor.codeLanguage"));

      const show = () => {
        const language: string = current.attrs.language ?? "";
        if (![...select.options].some((option) => option.value === language)) {
          select.add(new Option(language, language), 1);
        }
        select.value = language;
      };
      select.add(new Option(t("editor.plainText"), ""));
      for (const name of languages) select.add(new Option(name, name));
      show();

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
        stopEvent: (event) => tools.contains(event.target as globalThis.Node),
        ignoreMutation: (mutation) =>
          mutation.type !== "selection" && !code.contains(mutation.target),
      };
    };
  },
});

/** Every kind of content the editor knows. The names match those in to-doc and to-markdown. */
export function contentExtensions(placeholder: () => string): Extensions {
  return [
    StarterKit.configure({
      heading: false,
      hardBreak: false,
      code: false,
      codeBlock: false,
      bulletList: false,
      orderedList: false,
      listItem: false,
      underline: false,
      link: {
        openOnClick: false,
        defaultProtocol: "http",
        HTMLAttributes: { target: null, rel: null, class: null },
        isAllowedUri: (url) => isSafeHref(url) || /^www\./i.test(url),
        // Only what the reader of the Markdown sees as a link too, so "README.md" stays text.
        shouldAutoLink: (url) => /^(?:https?:\/\/|www\.)/i.test(url),
      },
      // Room for the cursor below blocks that it cannot leave by itself.
      trailingNode: {
        notAfter: ["heading", "bulletList", "orderedList", "taskList", "blockquote"],
      },
    }),
    Heading,
    HardBreak,
    Code,
    Underline,
    RawHtml,
    RawBlock,
    Mention,
    Bullets,
    Numbers,
    ListItem.extend({ content: "block+" }),
    Tasks,
    Task.configure({
      nested: true,
      a11y: {
        checkboxLabel: (_node, checked) => t(checked ? "editor.taskDone" : "editor.taskOpen"),
      },
    }),
    Table.configure({ cellMinWidth: 80, renderWrapper: true }),
    TableRow,
    TableHeader.extend(cellContent),
    TableCell.extend(cellContent),
    Picture.configure({ inline: true }),
    CodeBlock.configure({
      lowlight: highlighter,
      enableTabIndentation: true,
      tabSize: 2,
    }),
    Placeholder.configure({ placeholder }),
    Selection,
  ];
}
