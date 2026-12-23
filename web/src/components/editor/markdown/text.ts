import type { Inline } from "./syntax";

/** What a reader sees of a line, without its marks. */
export function plainText(nodes: Inline[]): string {
  return nodes
    .map((node) => {
      if ("children" in node) return plainText(node.children);
      if (node.type === "image") return node.alt;
      return node.type === "break" ? " " : node.type === "html" ? "" : node.text;
    })
    .join("");
}
