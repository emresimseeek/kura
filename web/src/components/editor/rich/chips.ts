import { Extension, InputRule } from "@tiptap/core";
import type { Node } from "@tiptap/pm/model";
import { Plugin, PluginKey } from "@tiptap/pm/state";
import { Decoration, DecorationSet } from "@tiptap/pm/view";
import { chipAttributes, chipColor, type IssueRefs } from "../issue-refs";
import { findIssueKeys } from "../references";

interface Chips {
  issues: IssueRefs;
  /** Every issue key in the text, for the component to look up. */
  keys: string[];
  decorations: DecorationSet;
}

export const chipsKey = new PluginKey<Chips>("issueChips");

const plainMarks = ["code", "link", "rawHtml"];

function decorate(doc: Node, issues: IssueRefs): Chips {
  const keys = new Set<string>();
  const decorations: Decoration[] = [];
  doc.descendants((block, position) => {
    if (!block.isTextblock) return true;
    if (block.type.spec.code) return false;
    // One sign for each picture, mention or line break, so places in the text stay places here.
    const text = block.textBetween(0, block.content.size, undefined, "\ufffc");
    for (const { key, from, to } of findIssueKeys(text)) {
      const start = position + 1 + from;
      const end = position + 1 + to;
      const plain = plainMarks.some((name) => {
        const type = doc.type.schema.marks[name];
        return type !== undefined && doc.rangeHasMark(start, end, type);
      });
      if (plain) continue;
      keys.add(key);
      const issue = issues.get(key);
      if (!issue) continue;
      const attributes = {
        ...chipAttributes(issue, text.slice(to)),
        "data-category": issue.status?.category ?? "",
      };
      const look = { class: "issue-chip", style: `--status: ${chipColor(issue)}`, "data-key": key };
      decorations.push(Decoration.inline(start, end, { ...attributes, ...look }));
    }
    return false;
  });
  return { issues, keys: [...keys], decorations: DecorationSet.create(doc, decorations) };
}

/** Shows issue keys with the title and status of the issue. The text itself stays the key. */
export const IssueChips = Extension.create({
  name: "issueChips",
  // "#" opens the list of issues. Someone who types the whole key does not need it any more.
  addInputRules: () => [
    new InputRule({
      find: /(?:^|\s)#[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*[\s.,;:!?)]$/,
      handler: ({ state, range, match }) => {
        const sign = range.from + match[0].indexOf("#");
        state.tr.delete(sign, sign + 1);
      },
    }),
  ],
  addProseMirrorPlugins: () => [
    new Plugin<Chips>({
      key: chipsKey,
      state: {
        init: (_config, state) => decorate(state.doc, new Map()),
        apply: (transaction, chips) => {
          const issues: IssueRefs | undefined = transaction.getMeta(chipsKey);
          if (!issues && !transaction.docChanged) return chips;
          return decorate(transaction.doc, issues ?? chips.issues);
        },
      },
      props: { decorations: (state) => chipsKey.getState(state)?.decorations },
      // Typing right after a chip, a browser may put a non-breaking space behind the key.
      // Not behind "#KEY": the rule above has to take the sign first.
      appendTransaction: (transactions, _old, { selection, tr }) => {
        if (!transactions.some((one) => one.docChanged) || !selection.empty) return null;
        const { $from, from } = selection;
        const before = $from.parent.textBetween(0, $from.parentOffset, undefined, "\ufffc");
        // Firefox does it one letter later.
        const found = /(?<![#A-Z0-9])[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*\u00a0(\S?)$/.exec(before);
        if (!found) return null;
        const end = from - (found[1]?.length ?? 0);
        return tr.insertText(" ", end - 1, end);
      },
    }),
  ],
});
