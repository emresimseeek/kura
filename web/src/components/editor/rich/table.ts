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

/** The cell with the cursor and what is around it. */
function cursorPlace(view: EditorView) {
  const { node } = view.domAtPos(view.state.selection.head);
  const cell = (node instanceof Element ? node : node.parentElement)?.closest("td, th");
  const box = cell?.closest<HTMLElement>(".table-box");
  const scroller = cell?.closest(".tableWrapper");
  const [first] = cell?.closest("table")?.rows[0]?.cells ?? [];
  if (!(cell instanceof HTMLTableCellElement) || !box || !scroller || !first) return null;
  return { cell, box, scroller, first, scrolls: box.hasAttribute("data-scrolls") };
}

/** Browsers scroll to where a cell that stays would be without that, when somebody types in it. */
function keepScrolled(view: EditorView) {
  const place = cursorPlace(view);
  if (!place?.scrolls || place.cell.cellIndex > 0) return;
  const { scroller } = place;
  const { scrollLeft } = scroller;
  requestAnimationFrame(() => {
    scroller.scrollLeft = scrollLeft;
  });
}

/**
 * Scrolls to the cursor in a table. The editor then does the rest as always, but it knows nothing of
 * what covers a cell, and it stops at one that stays in place because it takes that for visible.
 */
function showCursor(view: EditorView) {
  const place = cursorPlace(view);
  if (!place) return;
  const { cell, box, scroller, first } = place;
  const free = 5;
  const fade = 32;
  const cursor = view.coordsAtPos(view.state.selection.head);
  const fixed = first.getBoundingClientRect();

  if (place.scrolls && cell.cellIndex > 0) {
    const { right } = scroller.getBoundingClientRect();
    const whole = cell.getBoundingClientRect();
    // All of the cell, if there is room for it.
    const shown =
      whole.width <= right - fixed.right
        ? whole
        : { left: cursor.left - free, right: cursor.right + free };
    const before = shown.left - fixed.right;
    const after = shown.right - (cell.nextElementSibling ? right - fade : right);
    if (before < 0) scroller.scrollLeft += before;
    else if (after > 0) scroller.scrollLeft += Math.min(after, before);
  }

  const area = box.closest("[data-slot=scroll-area], [data-slot=dialog-body]");
  if (area) {
    const { top, bottom } = area.getBoundingClientRect();
    const { scrollMarginTop, scrollMarginBottom } = getComputedStyle(box);
    const { position, top: pinnedAt } = getComputedStyle(first);
    const belowHead =
      position === "sticky" && pinnedAt !== "auto" && cell.parentElement !== first.parentElement;
    const start = top + Number.parseFloat(scrollMarginTop) + (belowHead ? fixed.height : 0) + free;
    const end = bottom - Number.parseFloat(scrollMarginBottom) - free;
    if (cursor.top < start) area.scrollTop -= start - cursor.top;
    else if (cursor.bottom > end) area.scrollTop += cursor.bottom - end;
  }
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
          handleDOMEvents: { input: keepScrolled },
          handleScrollToSelection: (view) => {
            showCursor(view);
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
