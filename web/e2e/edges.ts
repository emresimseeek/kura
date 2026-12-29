/**
 * Runs in the page. Says where something visible stands beside the left or right edge that it
 * should meet. What counts is what people see: the text or icon of a button without border, the
 * border of one that has it.
 *
 * The edges are 16, 24 or 32 px inside the content area, depending on its width. Elements with
 * data-edges set them with their padding. Without any in the content, all of it is compared. A box
 * with a border counts as one thing, such as a calendar, whose bars have edges of their own.
 */
export function findOffEdges(): string[] {
  const tolerance = 1;
  /** A smaller distance is a mistake, a larger one an indentation or free space. */
  const near = 20;
  /**
   * Things side by side have no more than this between them. The texts of two buttons without border
   * have 22, and the text of a checkbox begins 24 inside: 16 for the box and 8 beside it.
   */
  const apart = 24;
  /** Content and the open issue are areas of their own, each with the gutter that fits its width. */
  function gutterOf(element: Element): number {
    const width = element.closest(".content-area")?.clientWidth ?? window.innerWidth;
    return width < 576 ? 16 : width < 896 ? 24 : 32;
  }
  /** Taller things stand beside several lines and are compared alone. */
  const tall = 56;

  /** Seen as one thing. The small robot on the picture of an agent stands over its corner. */
  const picture = "svg, img, canvas, [data-slot=user-avatar]";

  interface Seen {
    left: number;
    right: number;
    top: number;
    bottom: number;
    name: string;
    /** Text, a label or a field: it may end anywhere, unless something pushes it to the right. */
    ragged: boolean;
    /** A line of a text with several. Where it ends is up to its words, whatever pushes it. */
    wrapped: boolean;
    /** Buttons side by side are as wide as their labels and may end anywhere too. */
    button: boolean;
    /** Has no left or right side to compare: a scroll box cuts it off, or it is centered. */
    cutLeft: boolean;
    cutRight: boolean;
  }

  const isVisible = (color: string) => !/^(transparent|.*[,/]\s*0\))$/.test(color);

  const isBox = (element: Element, style: CSSStyleDeclaration) =>
    (parseFloat(style.borderLeftWidth) > 0 &&
      parseFloat(style.borderRightWidth) > 0 &&
      isVisible(style.borderLeftColor)) ||
    (isVisible(style.backgroundColor) && style.borderRadius !== "0px" && element.clientWidth > 0);

  /** What of it is not hidden by the boxes from `outer` on. */
  function see(outer: Element | null, rect: DOMRect, name: string, ragged: boolean): Seen[] {
    let { left, right, top, bottom } = rect;
    let cutLeft = false;
    let cutRight = false;
    for (let box = outer; box && box !== document.body; box = box.parentElement) {
      const style = getComputedStyle(box);
      if (style.overflowX === "visible") continue;
      const edge = box.getBoundingClientRect();
      const scrolls = style.overflowX !== "hidden" && box.scrollWidth > box.clientWidth + 1;
      left = Math.max(left, edge.left);
      right = Math.min(right, edge.right);
      // It goes on there, so nothing has to end at that edge.
      cutLeft ||= scrolls && box.scrollLeft > 0;
      cutRight ||= scrolls && box.scrollLeft + box.clientWidth < box.scrollWidth - 1;
    }
    if (right - left < 2 || bottom - top < 2) return [];
    const more = { wrapped: false, button: false, cutLeft, cutRight };
    return [{ left, right, top, bottom, name, ragged, ...more }];
  }

  /** Whether the text around has more than one line, also when parts of it are marked. */
  function wraps(element: Element): boolean {
    let block = element;
    while (block.parentElement && getComputedStyle(block).display === "inline") {
      block = block.parentElement;
    }
    const range = document.createRange();
    range.selectNodeContents(block);
    const [first, ...rest] = range.getClientRects();
    return first !== undefined && rest.some((rect) => rect.top > first.bottom - 4);
  }

  function collect(element: Element, into: Seen[]) {
    for (const node of element.childNodes) {
      if (node instanceof Text) {
        const text = node.data.trim();
        if (!text) continue;
        const range = document.createRange();
        range.setStart(node, node.data.indexOf(text));
        range.setEnd(node, node.data.indexOf(text) + text.length);
        const centered =
          getComputedStyle(element).textAlign === "center" && !element.closest("a, button");
        const wrapped = wraps(element);
        for (const rect of range.getClientRects()) {
          for (const seen of see(element, rect, text.slice(0, 40), true)) {
            const item = { ...seen, wrapped };
            into.push(centered ? { ...item, cutLeft: true, cutRight: true } : item);
          }
        }
        continue;
      }
      if (!(node instanceof Element) || node instanceof HTMLScriptElement) continue;
      if (!node.checkVisibility({ opacityProperty: true, visibilityProperty: true })) continue;
      // The numbers of the weeks stand in the gutter on purpose.
      if (node.matches("[data-edges], [data-gutter]")) continue;
      const style = getComputedStyle(node);
      const rect = node.getBoundingClientRect();
      const name =
        node.getAttribute("aria-label") ?? node.textContent?.trim().slice(0, 40) ?? node.tagName;
      if (node.matches(".rich-text")) {
        // Lists, quotes and tables inside a text have edges of their own.
        into.push(...see(element, rect, "text", true));
      } else if (node.matches("[data-list-item]")) {
        // Text in a list hangs behind its marker, so wrapped lines start inside the edge.
        into.push(...see(element, rect, name || "item", true));
      } else if (node.matches("[data-slot=calendar] table")) {
        // The numbers of a small month are centered in their columns.
        into.push(...see(element, rect, "month", false));
      } else if (node.querySelector(":scope > [aria-current]")) {
        // A chosen row counts by what is in it, as the rows around it do. Its fill reaches further.
        collect(node, into);
      } else if (node.matches(picture) || isBox(node, style)) {
        const button = node.matches("a, button");
        // A label, such as "Draft" behind who edited a page, is as wide as its word.
        const label = node.matches("[data-slot=badge]");
        for (const item of see(element, rect, name || node.tagName, label)) {
          into.push({ ...item, button });
        }
      } else if (node.matches("input, textarea")) {
        const inner = parseFloat(style.paddingLeft) + parseFloat(style.borderLeftWidth);
        const shown = new DOMRect(rect.x + inner, rect.y, rect.width - 2 * inner, rect.height);
        into.push(...see(element, shown, name || "input", true));
      } else {
        collect(node, into);
      }
    }
  }

  /** Things whose heights overlap stand in one line. */
  function linesOf(seen: Seen[]): Seen[][] {
    const lines: { bottom: number; items: Seen[] }[] = [];
    for (const item of seen.toSorted((a, b) => a.top - b.top)) {
      const line = lines.at(-1);
      if (item.bottom - item.top > tall) lines.unshift({ bottom: 0, items: [item] });
      else if (line && line.items.length > 0 && item.top < line.bottom - 2) {
        line.items.push(item);
        line.bottom = Math.max(line.bottom, item.bottom);
      } else lines.push({ bottom: item.bottom, items: [item] });
    }
    return lines.map((line) => line.items);
  }

  const problems: string[] = [];
  function check(scope: Element, inset: { left: number; right: number }) {
    const seen: Seen[] = [];
    collect(scope, seen);
    const box = scope.getBoundingClientRect();
    const left = box.left + inset.left;
    const right = box.right - inset.right;
    for (const line of linesOf(seen)) {
      const first = line.reduce((a, b) => (b.left < a.left ? b : a));
      const last = line.reduce((a, b) => (b.right > a.right ? b : a));
      const start = first.left - left;
      const end = last.right - right;
      if (!first.cutLeft && Math.abs(start) > tolerance && start < near) {
        problems.push(`left ${start.toFixed(1)}: ${first.name}`);
      }
      const before = Math.max(left, ...line.filter((item) => item !== last).map((i) => i.right));
      const loose =
        last.wrapped ||
        ((last.ragged || line.every((item) => item.button)) && last.left - before <= apart);
      const short = end < -tolerance && end > -near && !loose;
      if (!last.cutRight && (end > tolerance || short)) {
        problems.push(`right ${end.toFixed(1)}: ${last.name}`);
      }
    }
  }

  const scopes = [...document.querySelectorAll("[data-edges]")].filter((element) =>
    element.checkVisibility(),
  );
  for (const scope of scopes) {
    const style = getComputedStyle(scope);
    const inset = { left: parseFloat(style.paddingLeft), right: parseFloat(style.paddingRight) };
    // The parts of a page with two columns have none, the page around them has it.
    if (
      (inset.left || inset.right) &&
      !(inset.left === inset.right && inset.left === gutterOf(scope))
    ) {
      problems.push(`gutter ${inset.left} and ${inset.right} instead of ${gutterOf(scope)}`);
    }
    check(scope, inset);
  }
  const content = document.querySelector("#content");
  if (content && !scopes.some((scope) => content.contains(scope))) {
    check(content, { left: gutterOf(content), right: gutterOf(content) });
  }
  return problems;
}

/**
 * Runs in the page. Says where the window or a part of its frame would have to scroll to show all of
 * it, and where a panel does not keep the same distance from the window as the others.
 */
export function findOffFrame(): string[] {
  const problems: string[] = [];
  const panels = [...document.querySelectorAll(".panel")];
  const still = [document.documentElement, document.body, document.querySelector("#root")];
  for (const element of [...still, ...document.querySelectorAll("main"), ...panels]) {
    if (!element) continue;
    const name = element.id || element.localName;
    const down = element.scrollHeight - element.clientHeight;
    const aside = element.scrollWidth - element.clientWidth;
    if (down > 1) problems.push(`${name} is ${down} px too high`);
    if (aside > 1) problems.push(`${name} is ${aside} px too wide`);
  }
  for (const area of document.querySelectorAll("[data-slot=scroll-area]")) {
    const aside = area.scrollWidth - area.clientWidth;
    if (aside > 1) problems.push(`an area cuts ${aside} px off at the side`);
  }
  const free = window.innerWidth < 768 ? 0 : 12;
  const boxes = panels.map((panel) => panel.getBoundingClientRect());
  const distances = boxes.flatMap((box) => [box.top, window.innerHeight - box.bottom]);
  if (boxes.length > 0) {
    distances.push(window.innerWidth - Math.max(...boxes.map((box) => box.right)));
  }
  for (const distance of distances) {
    if (Math.abs(distance - free) > 0.5) problems.push(`a panel is ${distance} px from the window`);
  }
  return problems;
}

/**
 * Runs in the page. Resolves when the window has this size and has drawn it, and what listens to
 * the size has changed the page. Before that, the layout of the old size could be measured.
 */
export async function drawn(size: { width: number; height: number }) {
  const frame = () => new Promise(requestAnimationFrame);
  while (window.innerWidth !== size.width || window.innerHeight !== size.height) await frame();
  // The first frame tells the listeners, the second shows what they changed.
  await frame();
  await frame();
  await new Promise((resolve) => setTimeout(resolve));
}
