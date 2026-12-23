import { type Extensions, mergeAttributes } from "@tiptap/core";
import { Table, TableCell, TableHeader, TableRow } from "@tiptap/extension-table";
import type { Node } from "@tiptap/pm/model";
import { Plugin, PluginKey } from "@tiptap/pm/state";
import { Decoration, DecorationSet, type EditorView } from "@tiptap/pm/view";
import { columnAttributes, watchTable } from "../table-box";

/** Cells hold lines of text, which is all a Markdown table can. */
const cellContent = { content: "paragraph+" };

const lengths = new WeakMap<Node, number>();

/** How many characters the longest line of a cell has. Asked again only when the cell changes. */
function longestLine(cell: Node): number {
  const known = lengths.get(cell);
  if (known !== undefined) return known;
  let longest = 0;
  cell.forEach((line) => {
    let length = 0;
    line.forEach((node) => {
      length = node.type.name === "hardBreak" ? 0 : length + node.nodeSize;
      longest = Math.max(longest, length);
    });
  });
  lengths.set(cell, longest);
  return longest;
}

/** Tells the first row how long the texts of its columns are, for their widths in content.css. */
function markColumns(doc: Node): DecorationSet {
  const marks: Decoration[] = [];
  doc.descendants((table, position) => {
    if (table.type.name !== "table") return !table.isTextblock;
    const columns: number[] = [];
    table.forEach((row) => {
      row.forEach((cell, _offset, column) => {
        columns[column] = Math.max(columns[column] ?? 0, longestLine(cell));
      });
    });
    table.firstChild?.forEach((cell, offset, column) => {
      const attributes = columnAttributes(columns[column] ?? 0);
      if (!attributes) return;
      const from = position + 2 + offset;
      const { chars, ...rest } = attributes;
      marks.push(
        Decoration.node(from, from + cell.nodeSize, { ...rest, style: `--chars: ${chars}` }),
      );
    });
    return false;
  });
  return DecorationSet.create(doc, marks);
}

/**
 * The first column stays while a table scrolls sideways, and its first row while the page does.
 * Moves the cursor out from below them. The editor then does the rest as always.
 */
function uncoverCursor(view: EditorView) {
  const { node } = view.domAtPos(view.state.selection.head);
  const cell = (node instanceof Element ? node : node.parentElement)?.closest("td, th");
  const table = cell?.closest("table");
  const [first] = table?.rows[0]?.cells ?? [];
  if (!(cell instanceof HTMLTableCellElement) || !table || !first) return;
  const free = 5;
  const cursor = view.coordsAtPos(view.state.selection.head);
  const fixed = first.getBoundingClientRect();
  const scroller = table.closest(".tableWrapper");
  if (scroller && cell.cellIndex > 0 && isPinned(first, "left")) {
    const { left, width } = cell.getBoundingClientRect();
    // All of the cell, if there is room for it.
    const start = width < scroller.clientWidth - fixed.width ? left : cursor.left - free;
    scroller.scrollLeft -= Math.max(0, fixed.right - start);
  }
  const area = table.closest("[data-slot=scroll-area]");
  if (area && cell.parentElement !== first.parentElement && isPinned(first, "top")) {
    area.scrollTop -= Math.max(0, fixed.bottom + free - cursor.top);
  }
}

function isPinned(cell: Element, side: "left" | "top"): boolean {
  const style = getComputedStyle(cell);
  return style.position === "sticky" && style[side] !== "auto";
}

const columnsKey = new PluginKey<DecorationSet>("tableColumns");

const TableInBox = Table.extend({
  addNodeView() {
    return ({ node, HTMLAttributes }) => {
      const box = document.createElement("div");
      box.className = "table-box";
      const scroller = box.appendChild(document.createElement("div"));
      scroller.className = "tableWrapper";
      const table = scroller.appendChild(document.createElement("table"));
      const attributes = mergeAttributes(this.options.HTMLAttributes, HTMLAttributes);
      for (const [name, value] of Object.entries(attributes)) {
        if (value !== undefined && value !== null) table.setAttribute(name, String(value));
      }
      const rows = table.appendChild(document.createElement("tbody"));
      const bar = box.appendChild(document.createElement("div"));
      bar.className = "table-bar";
      bar.contentEditable = "false";
      bar.appendChild(document.createElement("div"));
      // The cursor stays in the text while the pointer moves the bar.
      bar.addEventListener("mousedown", (event) => event.preventDefault());
      const stop = watchTable(box, "bar");
      let current = node;
      return {
        dom: box,
        contentDOM: rows,
        update: (updated) => {
          if (!updated.sameMarkup(current)) return false;
          current = updated;
          return true;
        },
        stopEvent: ({ target }) => target === bar,
        ignoreMutation: (mutation) =>
          mutation.type !== "selection" && !rows.contains(mutation.target),
        destroy: stop,
      };
    };
  },
  addProseMirrorPlugins() {
    return [
      ...(this.parent?.() ?? []),
      new Plugin<DecorationSet>({
        key: columnsKey,
        state: {
          init: (_config, state) => markColumns(state.doc),
          apply: (transaction, marks) =>
            transaction.docChanged ? markColumns(transaction.doc) : marks,
        },
        props: {
          decorations: (state) => columnsKey.getState(state),
          handleScrollToSelection: (view) => {
            uncoverCursor(view);
            return false;
          },
        },
      }),
    ];
  },
});

export const tables: Extensions = [
  TableInBox,
  TableRow,
  TableHeader.extend(cellContent),
  TableCell.extend(cellContent),
];
