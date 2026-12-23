import { Editor } from "@tiptap/core";
import { TextSelection } from "@tiptap/pm/state";
import { contentExtensions } from "./schema";
import { ValueSync } from "./value-sync";

const form = [
  "### Steps <!-- required -->",
  "",
  "<!-- What did you do?",
  "One step in a line. -->",
  "",
  "Pressed Save.",
  "",
  "- <!-- more --> None",
  "",
  "```html",
  "<!-- code -->",
  "```",
  "",
  "`<!-- also code -->` and <kbd>x</kbd>",
  "",
].join("\n");

let editor: Editor;
let value = form;
beforeEach(() => {
  value = form;
  let sync: ValueSync;
  editor = new Editor({
    element: document.body.appendChild(document.createElement("div")),
    extensions: contentExtensions(() => ""),
    onBeforeCreate: ({ editor }) => {
      sync = new ValueSync(form, editor.schema);
      Object.assign(editor.options, { content: sync.doc });
    },
    onTransaction: ({ editor, transaction, appendedTransactions }) => {
      value = sync.record([transaction, ...appendedTransactions], editor.state.doc) ?? value;
    },
  });
});
afterEach(() => editor.destroy());

const texts = (selector: string) =>
  [...editor.view.dom.querySelectorAll(selector)].map((element) => element.textContent);

function cursorBefore(text: string) {
  let place = -1;
  editor.state.doc.descendants((node, position) => {
    if (node.isText && place < 0 && node.text?.includes(text)) {
      place = position + node.text.indexOf(text);
    }
  });
  editor.view.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, place)));
}

it("marks comments in HTML, but no code and no other tag", () => {
  expect(texts(".html-comment")).toEqual([
    "<!-- required -->",
    "<!-- What did you do?\nOne step in a line. -->",
    "<!-- more -->",
  ]);
  expect(texts(".is-near")).toEqual([]);
});

it("shows only the comment that the cursor comes to", () => {
  cursorBefore("Save");
  expect(texts(".is-near")).toEqual([]);
  cursorBefore("Pressed");
  expect(texts(".is-near")).toEqual(["<!-- What did you do?\nOne step in a line. -->"]);
  editor.commands.selectAll();
  expect(texts(".is-near")).toHaveLength(3);
});

it("keeps the comments when something else is changed", () => {
  cursorBefore("Save");
  editor.commands.insertContent("hard on ");
  expect(value).toBe(form.replace("Pressed Save", "Pressed hard on Save"));
});
