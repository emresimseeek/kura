import type { Attrs, Mark, Node, Schema } from "@tiptap/pm/model";
import type { Block, Inline } from "../markdown/syntax";
import { splitWidth, userLink } from "../references";
import { isIssueList } from "../types";

/** Builds editor nodes from parsed Markdown. Every block becomes exactly one node. */
export function blockNode(block: Block, schema: Schema): Node {
  const create = (name: string, attrs: Attrs | null, content?: readonly Node[]) => {
    const type = schema.nodes[name];
    if (!type) throw new Error(`Unknown node ${name}`);
    return type.create(attrs, content);
  };
  const text = (value: string) => (value ? [schema.text(value)] : []);
  const filled = (blocks: Block[]) =>
    blocks.length > 0
      ? blocks.map((child) => blockNode(child, schema))
      : [create("paragraph", null)];

  switch (block.type) {
    case "paragraph":
      return create("paragraph", null, inlineNodes(block.children, schema));
    case "heading":
      return create("heading", { level: block.level }, inlineNodes(block.children, schema));
    case "quote":
      return create("blockquote", { kind: block.kind }, filled(block.children));
    case "fold":
      return create("details", { startsOpen: block.open }, [
        create("detailsSummary", null, text(block.label)),
        create("detailsContent", null, filled(block.children)),
      ]);
    case "code": {
      const { language, meta } = block;
      // Only where the lists are drawn. Elsewhere it is code like any other.
      if (isIssueList(language) && schema.nodes.issueList) {
        return create("issueList", { language, meta, text: block.text });
      }
      return create("codeBlock", { language, meta }, text(block.text));
    }
    case "rule":
      return create("horizontalRule", null);
    case "raw":
      return create("rawBlock", null, text(block.text));
    case "list": {
      const { ordered, start, marker, tight } = block;
      const tasks = block.items.some((item) => item.checked !== null);
      const items = block.items.map((item) =>
        tasks
          ? create("taskItem", { checked: item.checked }, filled(item.children))
          : create("listItem", null, filled(item.children)),
      );
      if (tasks) return create("taskList", { ordered, start, marker, tight }, items);
      if (ordered) return create("orderedList", { start, marker, tight }, items);
      return create("bulletList", { marker, tight }, items);
    }
    case "table": {
      const rows = block.rows.map((row, y) =>
        create(
          "tableRow",
          null,
          row.map((cell, x) =>
            create(y === 0 ? "tableHeader" : "tableCell", { align: block.align[x] ?? null }, [
              create("paragraph", null, inlineNodes(cell, schema)),
            ]),
          ),
        ),
      );
      return create("table", null, rows);
    }
  }
}

export function inlineNodes(nodes: Inline[], schema: Schema, marks: readonly Mark[] = []): Node[] {
  return nodes.flatMap((node) => inlineNode(node, schema, marks));
}

function inlineNode(node: Inline, schema: Schema, marks: readonly Mark[]): Node[] {
  const marked = (name: string, attrs?: Attrs) =>
    schema.marks[name]?.create(attrs).addToSet(marks) ?? marks;

  switch (node.type) {
    case "text":
      return node.text ? [schema.text(node.text, marks)] : [];
    case "code":
      return node.text ? [schema.text(node.text, marked("code"))] : [];
    case "html":
      return [schema.text(node.text, marked("rawHtml"))];
    case "break":
      return [schema.node("hardBreak", { markup: node.markup }, undefined, marks)];
    case "image": {
      const { alt, title } = node;
      return [schema.node("image", { ...splitWidth(node.src), alt, title }, undefined, marks)];
    }
    case "strong":
      return inlineNodes(node.children, schema, marked("bold"));
    case "em":
      return inlineNodes(node.children, schema, marked("italic"));
    case "strike":
      return inlineNodes(node.children, schema, marked("strike"));
    case "underline":
      return inlineNodes(node.children, schema, marked("underline"));
    case "link": {
      const user = userLink(node);
      if (user) return [schema.node("mention", user, undefined, marks)];
      const { href, title, children } = node;
      return inlineNodes(children, schema, marked("link", { href, title }));
    }
  }
}
