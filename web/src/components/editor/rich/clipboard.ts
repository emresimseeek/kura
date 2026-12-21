import { Fragment, type Node, type Schema, Slice } from "@tiptap/pm/model";
import { parseMarkdown } from "../markdown/blocks";
import { blockNode } from "./to-doc";
import { blockMarkdown, contentMarkdown, inlineMarkdown } from "./to-markdown";

const lists = new Set(["bulletList", "orderedList", "taskList"]);

/** What a slice holds: part of one text block, or a node with whole blocks in it. */
function contentOf(slice: Slice, schema: Schema): { node: Node; part: boolean } {
  let { content } = slice;
  let container: Node | null = null;
  for (let depth = 0; content.childCount === 1 && content.firstChild; depth += 1) {
    const node = content.firstChild;
    const part = depth < slice.openStart || depth < slice.openEnd;
    if (node.isTextblock || !part) {
      return { node: node.isInline ? schema.node("paragraph", null, content) : node, part };
    }
    container = node;
    content = node.content;
  }
  const first = content.firstChild?.type.name;
  if (first === "tableRow") return { node: schema.node("table", null, content), part: false };
  if (first === "tableCell" || first === "tableHeader") {
    const row = schema.node("tableRow", null, content);
    return { node: schema.node("table", null, row), part: false };
  }
  if (container && lists.has(container.type.name)) {
    return { node: container.copy(content), part: false };
  }
  const inline = content.firstChild?.isInline;
  return { node: schema.node(inline ? "paragraph" : "doc", null, content), part: Boolean(inline) };
}

const lineText = (node: Node) =>
  node.textBetween(0, node.content.size, "\n", (leaf) =>
    leaf.type.name === "image" ? (leaf.attrs.alt ?? "") : (leaf.type.spec.leafText?.(leaf) ?? ""),
  );

export function sliceMarkdown(slice: Slice, schema: Schema): string {
  const { node, part } = contentOf(slice, schema);
  if (node.type.name === "doc") return contentMarkdown(node);
  if (!part) return blockMarkdown(node);
  return node.type.spec.code ? node.textContent : inlineMarkdown(node);
}

/** Part of a line is copied as plain text, and more than that as Markdown. */
export function sliceText(slice: Slice, schema: Schema): string {
  const { node, part } = contentOf(slice, schema);
  if (part || node.type.name === "paragraph") return lineText(node);
  return node.type.name === "doc" ? contentMarkdown(node) : blockMarkdown(node);
}

/** Lets the first and last paragraph join the text around the place they are put in. */
function openSlice(nodes: Node[]): Slice {
  const open = (node: Node | undefined) => (node?.type.name === "paragraph" ? 1 : 0);
  return new Slice(Fragment.from(nodes), open(nodes[0]), open(nodes.at(-1)));
}

export function markdownSlice(markdown: string, schema: Schema): Slice {
  return openSlice(parseMarkdown(markdown).map(({ block }) => blockNode(block, schema)));
}

export function plainSlice(text: string, schema: Schema): Slice {
  const lines = text.split(/(?:\r\n?|\n)+/);
  return openSlice(
    lines.map((line) => schema.node("paragraph", null, line ? schema.text(line) : undefined)),
  );
}
