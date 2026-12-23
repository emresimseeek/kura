import type { Node, Schema } from "@tiptap/pm/model";
import { type EditorState, TextSelection, type Transaction } from "@tiptap/pm/state";
import { Mapping, type StepMap } from "@tiptap/pm/transform";
import { boxesIn } from "@/lib/ticks";
import { parseMarkdown } from "../markdown/blocks";
import { blockNode } from "./to-doc";
import { blockMarkdown, isFenced, listMarker } from "./to-markdown";

/**
 * The ticks of all checkboxes in a block, in their order, if it is the same as another one in
 * everything else.
 */
function ticksBesides(node: Node, other: Node, ticks: boolean[] = []): boolean[] | null {
  if (!node.isBlock || node.isTextblock) return node.eq(other) ? ticks : null;
  if (node.childCount !== other.childCount) return null;
  const { checked } = node.attrs;
  const isBox = node.type.name === "taskItem" && typeof checked === "boolean";
  const same = isBox && typeof other.attrs.checked === "boolean" ? { checked } : {};
  if (!node.hasMarkup(other.type, { ...other.attrs, ...same }, other.marks)) return null;
  if (isBox) ticks.push(checked);
  for (let i = 0; i < node.childCount; i += 1) {
    if (!ticksBesides(node.child(i), other.child(i), ticks)) return null;
  }
  return ticks;
}

interface Source {
  node: Node;
  text: string;
  /** Where the signs of its checkboxes stand in the text. */
  boxes: number[];
}

/**
 * Remembers how every block was written. A block nobody touched is saved exactly as it was, so
 * opening and changing one paragraph never rewrites the rest of the text.
 */
class SourceText {
  private blocks: Source[] = [];
  /** The white space before each block, and after the last one. */
  private gaps: string[] = [""];
  private positions = new WeakMap<Node, number>();
  private written = new WeakMap<Node, string>();

  read(markdown: string, schema: Schema): Node {
    const parsed = parseMarkdown(markdown);
    let end = 0;
    this.gaps = [];
    this.positions = new WeakMap();
    this.written = new WeakMap();
    this.blocks = parsed.map(({ block, from, to }, index) => {
      const node = blockNode(block, schema);
      this.positions.set(node, index);
      this.gaps.push(markdown.slice(end, from));
      end = to;
      const boxes = boxesIn(block).map((place) => place - from);
      return { node, text: markdown.slice(from, to), boxes };
    });
    this.gaps.push(markdown.slice(end));
    const nodes = this.blocks.map((block) => block.node);
    return schema.topNodeType.create(null, nodes.length ? nodes : schema.node("paragraph"));
  }

  write(doc: Node): string {
    const nodes: Node[] = [];
    doc.forEach((node) => {
      // An empty paragraph has no form in Markdown.
      if (node.type.name !== "paragraph" || node.childCount > 0) nodes.push(node);
    });

    let out = "";
    let previous = -1;
    /** The last block of the source that has its place already. */
    let last = -1;
    let marker: string | null = null;
    for (const [i, node] of nodes.entries()) {
      const { index, text } = this.find(node, previous + 1, last + 1);
      last = Math.max(last, index);
      const follows = index >= 0 && index === previous + 1 && (i === 0) === (index === 0);
      // After other text than before, the source could be read in another way.
      const unsafe =
        /^[ \t]/.test(text) ||
        (marker !== null && listMarker(node) === marker) ||
        (isFenced(node) && index === this.blocks.length - 1);
      if (index >= 0 && (follows ? !this.isOpenAtEnd(index, i < nodes.length - 1) : !unsafe)) {
        out += follows ? this.gaps[index] : out && "\n\n";
        out += text;
        previous = index;
        marker = listMarker(node);
        continue;
      }
      const fresh = this.render(node, marker);
      if (!fresh) continue;
      out += (out && "\n\n") + fresh;
      previous = -2;
      marker = listMarker(node, marker);
    }
    if (nodes.length === 0) return this.blocks.length === 0 ? (this.gaps[0] ?? "") : "";
    return this.blocks.length === 0 ? out : out + (this.gaps.at(-1) ?? "");
  }

  /** The last code block may lack its closing line, and would swallow what is added after it. */
  private isOpenAtEnd(index: number, more: boolean): boolean {
    const last = index === this.blocks.length - 1;
    return last && more && isFenced(this.blocks[index]?.node);
  }

  /** The block of the source that a node still is, and its text. The index is -1 for a new one. */
  private find(node: Node, expected: number, next: number): { index: number; text: string } {
    const at = (index: number) => ({ index, text: this.blocks[index]?.text ?? "" });
    const position = this.positions.get(node);
    if (position !== undefined) return at(position);
    if (this.written.has(node)) return at(-1);
    // Undo and pasting make new nodes that equal the old ones.
    if (this.blocks[expected]?.node.eq(node)) return at(expected);
    const ticked = this.ticked(node, expected) ?? this.ticked(node, next);
    if (ticked !== null) return ticked;
    const same = this.blocks.findIndex((block) => block.node.eq(node));
    if (same >= 0) return at(same);
    for (let index = next + 1; index < this.blocks.length; index += 1) {
      const found = this.ticked(node, index);
      if (found) return found;
    }
    return at(-1);
  }

  /** A tick changes only the sign between the brackets, and never how the list is written. */
  private ticked(node: Node, index: number): { index: number; text: string } | null {
    const source = this.blocks[index];
    if (!source || source.boxes.length === 0) return null;
    const ticks = ticksBesides(node, source.node);
    if (ticks?.length !== source.boxes.length) return null;
    const signs = [...source.boxes].entries();
    let { text } = source;
    for (const [i, place] of signs) {
      const was = text[place] !== " ";
      if (was !== ticks[i])
        text = text.slice(0, place) + (ticks[i] ? "x" : " ") + text.slice(place + 1);
    }
    return { index, text };
  }

  private render(node: Node, avoid: string | null): string {
    const plain = listMarker(node) !== avoid || avoid === null;
    const known = plain ? this.written.get(node) : undefined;
    if (known !== undefined) return known;
    const text = blockMarkdown(node, avoid);
    if (plain) this.written.set(node, text);
    return text;
  }
}

/** A value given to onChange that has not come back as the value yet. */
interface Sent {
  text: string;
  doc: Node;
  /** How many steps led to it. */
  steps: number;
}

export interface Received {
  /** Brings the document up to date. */
  transaction: Transaction | null;
  /** Set when the result differs from the value, because it holds unsent typing as well. */
  changed: string | null;
}

/**
 * Keeps the document and the value of the editor in step. A value that arrives is one of three:
 * an echo of something typed here, which changes nothing; a change made elsewhere, which is merged
 * around the cursor; or a change to the very text being typed, where the typed text wins.
 */
export class ValueSync {
  readonly doc: Node;
  private readonly schema: Schema;
  private readonly source = new SourceText();
  private text: string;
  /** The document as of the last value both sides agree on, and the steps made since. */
  private base: Node;
  private steps: StepMap[] = [];
  private sent: Sent[] = [];

  constructor(value: string, schema: Schema) {
    this.schema = schema;
    this.text = value;
    this.doc = this.source.read(value, schema);
    this.base = this.doc;
  }

  /** Records a change made in the editor. Returns the new value, or null if it is the same. */
  record(transactions: readonly Transaction[], doc: Node): string | null {
    for (const transaction of transactions) this.steps.push(...transaction.mapping.maps);
    const text = this.source.write(doc);
    if (text === this.text) return null;
    this.text = text;
    this.sent.push({ text, doc, steps: this.steps.length });
    if (this.sent.length > 200) this.sent.shift();
    return text;
  }

  receive(value: string, state: EditorState): Received {
    if (value === this.text) {
      this.agree(state.doc, this.steps.length);
      this.sent = [];
      return { transaction: null, changed: null };
    }
    const echo = this.sent.findIndex((sent) => sent.text === value);
    const acknowledged = this.sent[echo];
    if (acknowledged) {
      this.sent = this.sent
        .slice(echo + 1)
        .map((sent) => ({ ...sent, steps: sent.steps - acknowledged.steps }));
      this.agree(acknowledged.doc, acknowledged.steps);
      return { transaction: null, changed: null };
    }

    const transaction = this.merge(this.source.read(value, this.schema), state);
    const doc = transaction?.doc ?? state.doc;
    this.text = this.source.write(doc);
    this.agree(doc, this.steps.length);
    this.sent = [];
    return { transaction, changed: this.text === value ? null : this.text };
  }

  private agree(doc: Node, steps: number) {
    this.base = doc;
    this.steps = this.steps.slice(steps);
  }

  private merge(next: Node, state: EditorState): Transaction | null {
    const base = withoutTrailingBlank(this.base);
    const start = base.content.findDiffStart(next.content);
    const ends = base.content.findDiffEnd(next.content);
    if (start === null || !ends) return null;
    // Repeated text can make the two ends overlap the start.
    const overlap = Math.max(0, start - Math.min(ends.a, ends.b));
    const end = ends.a + overlap;

    const mapping = new Mapping(this.steps);
    const from = mapping.map(start, -1);
    // The blank line that the editor adds at the end is a step, but nobody typed it.
    const present = withoutTrailingBlank(state.doc);
    const to = Math.max(from, Math.min(mapping.map(end, 1), present.content.size));
    if (!state.doc.slice(from, to).eq(base.slice(start, end))) return null;

    const { head } = state.selection;
    let tr = state.tr.replace(from, to, next.slice(start, ends.b + overlap));
    if (present.eq(base) && !withoutTrailingBlank(tr.doc).eq(next)) {
      tr = state.tr.replaceWith(0, state.doc.content.size, next.content);
    }
    if (head > from && head < to) {
      const position = Math.min(head, tr.doc.content.size);
      tr.setSelection(TextSelection.near(tr.doc.resolve(position)));
    }
    return tr.setMeta("addToHistory", false);
  }
}

/** The editor adds an empty paragraph after a table or code, to leave room for the cursor. */
function withoutTrailingBlank(doc: Node): Node {
  const last = doc.lastChild;
  if (doc.childCount < 2 || last?.type.name !== "paragraph" || last.childCount > 0) return doc;
  return doc.cut(0, doc.content.size - last.nodeSize);
}
