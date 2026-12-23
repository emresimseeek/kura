import { Editor } from "@tiptap/core";
import { IssueList } from "./issue-list";
import { contentExtensions } from "./schema";
import { ValueSync } from "./value-sync";

let editor: Editor;
let sync: ValueSync;

/** An editor on a page that is open and has done all that it does by itself. */
function open(text: string) {
  editor = new Editor({
    element: document.body.appendChild(document.createElement("div")),
    extensions: [...contentExtensions(() => ""), IssueList],
    onBeforeCreate: ({ editor }) => {
      sync = new ValueSync(text, editor.schema);
      Object.assign(editor.options, { content: sync.doc });
    },
    onTransaction: ({ editor, transaction, appendedTransactions }) => {
      const own = transaction.getMeta("external") ? [] : [transaction];
      sync.record([...own, ...appendedTransactions], editor.state.doc);
    },
  });
  editor.view.dispatch(editor.state.tr);
}

/** A new text of somebody else. Returns what differs from it because of own typing. */
function receive(text: string) {
  const { transaction, changed } = sync.receive(text, editor.state);
  if (transaction) editor.view.dispatch(transaction.setMeta("external", true));
  return changed;
}

afterEach(() => editor.destroy());

const ends = {
  code: "```text\nx\n```",
  table: "| a | b |\n| --- | --- |\n| 1 | 2 |",
  fold: "<details>\n<summary>More</summary>\n\nHidden\n\n</details>",
  "list of issues": "```issues\nlimit: 5\n```",
  list: "- one\n- two",
  heading: "## End",
  paragraph: "End",
};

describe.each(Object.entries(ends))("a page that ends with a %s", (_name, end) => {
  const text = `Start\n\n${end}\n`;
  const more = `${text}\nAdded by somebody else.\n`;

  it("takes what others add below, and again what they take away", () => {
    open(text);
    expect(receive(more)).toBeNull();
    expect(editor.state.doc.textContent).toContain("Added by somebody else.");
    expect(receive(text)).toBeNull();
    expect(editor.state.doc.textContent).not.toContain("Added");
    expect(receive("Start\n")).toBeNull();
    expect(editor.state.doc.textContent).toBe("Start");
  });

  it("keeps own typing above it as well", () => {
    open(text);
    editor.commands.insertContentAt(1, "My ");
    expect(receive(more)).toBe(`My ${more}`);
  });
});

it("still lets own typing at the end win over other text there", () => {
  open(`Start\n\n${ends.code}\n`);
  editor.commands.focus("end");
  editor.commands.insertContent("Mine");
  expect(receive(`Start\n\n${ends.code}\n\nTheirs\n`)).toContain("Mine");
});
