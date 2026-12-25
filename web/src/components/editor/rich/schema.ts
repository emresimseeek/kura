import {
  type Extensions,
  InputRule,
  type InputRuleMatch,
  isAndroid,
  isiOS,
  Mark,
  markInputRule,
  mergeAttributes,
  Node,
  textblockTypeInputRule,
} from "@tiptap/core";
import { Image } from "@tiptap/extension-image";
import { BulletList, ListItem, OrderedList, TaskItem, TaskList } from "@tiptap/extension-list";
import { Placeholder, Selection } from "@tiptap/extensions";
import StarterKit from "@tiptap/starter-kit";
import type { Person } from "@/api/types";
import { t } from "@/i18n";
import { personName } from "@/lib/person";
import { isOwnPath, isSafeHref } from "../references";
import { Callouts } from "./callout";
import { CodeBlock } from "./code-block";
import { Comments } from "./comments";
import { folds } from "./fold";
import { pictureView } from "./picture";
import { tables } from "./table";

/** Kept with the node to write it back the way it was, but not part of the HTML. */
const kept = <Value>(value: Value) => ({ default: value, rendered: false });

/** The text itself. Only it holds folded parts, so that none is in a list, a quote or another one. */
const Document = Node.create({ name: "doc", topNode: true, content: "(block | details)+" });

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

export interface MentionStorage {
  people: Map<string, Person>;
  refresh: Set<() => void>;
}

const Mention = Node.create<Record<string, never>, MentionStorage>({
  name: "mention",
  group: "inline",
  inline: true,
  atom: true,
  addStorage: () => ({ people: new Map(), refresh: new Set() }),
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
  addNodeView() {
    const storage = this.storage;
    return ({ node: initial }) => {
      let node = initial;
      const dom = document.createElement("a");
      dom.className = "mention";
      dom.contentEditable = "false";
      const paint = () => {
        dom.dataset.user = node.attrs.id;
        dom.href = `/u/${node.attrs.id}`;
        const known = storage.people.get(node.attrs.id);
        const text = known ? personName(known) : node.attrs.label;
        dom.textContent = `@${text}`;
        if (known) dom.title = text;
        else dom.removeAttribute("title");
      };
      paint();
      storage.refresh.add(paint);
      return {
        dom,
        update: (updated) => {
          if (updated.type !== node.type) return false;
          node = updated;
          paint();
          return true;
        },
        destroy: () => {
          storage.refresh.delete(paint);
        },
      };
    };
  },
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
  addNodeView() {
    const create = this.parent?.();
    if (!create) return null;
    return (props) => {
      const item = create(props);
      const { editor, getPos } = props;
      // The library puts the focus into the text first. On a phone that moves the page away and opens
      // the keyboard, and a tick needs neither.
      const tick = (event: Event) => {
        const box = event.target;
        const isOwn = box instanceof HTMLInputElement && box.closest("li") === item.dom;
        const position = getPos();
        if (!isOwn || !editor.isEditable || position === undefined) return;
        event.stopPropagation();
        editor.view.dispatch(editor.state.tr.setNodeAttribute(position, "checked", box.checked));
      };
      if (isiOS() || isAndroid()) item.dom.addEventListener("change", tick, { capture: true });
      return item;
    };
  },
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

/** Every kind of content the editor knows. The names match those in to-doc and to-markdown. */
export function contentExtensions(placeholder: () => string): Extensions {
  return [
    StarterKit.configure({
      document: false,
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
    Document,
    Heading,
    HardBreak,
    Code,
    Underline,
    RawHtml,
    RawBlock,
    Comments,
    ...folds,
    Callouts,
    Mention,
    Bullets,
    Numbers,
    ListItem.extend({ content: "block+" }),
    Tasks,
    Task.configure({
      nested: true,
      // The editor draws the item itself and leaves this out, but the styles need it.
      HTMLAttributes: { "data-type": "taskItem" },
      a11y: {
        checkboxLabel: (_node, checked) => t(checked ? "editor.taskDone" : "editor.taskOpen"),
      },
    }),
    ...tables,
    Picture.configure({ inline: true }),
    CodeBlock,
    Placeholder.configure({ placeholder }),
    Selection,
  ];
}
