const printTableAttr = "data-print-table";

/**
 * TipTap renders tables with the header row inside <tbody>. Chromium only repeats <thead> across
 * printed pages, so build a print-only clone with a proper <thead> without touching ProseMirror's
 * DOM.
 */
function preparePrintTables() {
  clearPrintTables();
  for (const wrapper of document.querySelectorAll<HTMLElement>(".rich-text .tableWrapper")) {
    const table = wrapper.querySelector<HTMLTableElement>(":scope > table");
    if (!table || table.querySelector(":scope > thead")) continue;
    const firstRow = table.querySelector<HTMLTableRowElement>(":scope > tbody > tr:first-child");
    if (!firstRow || firstRow.children.length === 0) continue;
    const isHeader = [...firstRow.children].every((cell) => cell.tagName === "TH");
    if (!isHeader) continue;

    const clone = table.cloneNode(true) as HTMLTableElement;
    clone.setAttribute(printTableAttr, "");
    const tbody = clone.querySelector<HTMLTableSectionElement>(":scope > tbody");
    const clonedFirst = tbody?.querySelector<HTMLTableRowElement>(":scope > tr:first-child");
    if (!tbody || !clonedFirst) continue;
    const thead = document.createElement("thead");
    thead.appendChild(clonedFirst);
    clone.insertBefore(thead, tbody);
    wrapper.appendChild(clone);
  }
}

function clearPrintTables() {
  for (const clone of document.querySelectorAll(`table[${printTableAttr}]`)) {
    clone.remove();
  }
}

export function initPrint() {
  const media = window.matchMedia("print");
  window.addEventListener("beforeprint", preparePrintTables);
  window.addEventListener("afterprint", clearPrintTables);
  media.addEventListener("change", (event) => {
    if (event.matches) preparePrintTables();
    else clearPrintTables();
  });
}
