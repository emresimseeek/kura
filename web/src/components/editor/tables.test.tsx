import { Editor } from "@tiptap/core";
import { renderWithClient } from "@/test/render";
import { Markdown } from "./markdown-view";
import { contentExtensions } from "./rich/schema";
import { ValueSync } from "./rich/value-sync";

const sentence = "Contains, on name, email and phone, whatever comes first";
const cells = (...rows: string[][]) => rows.map((row) => `| ${row.join(" | ")} |\n`).join("");
const text = cells(
  ["Function", "Before **and** after", "State", "Lines"],
  ["---", "---", "---", "---"],
  ["Search", sentence, "half_done", "Nine words<br>in three lines<br>of a cell"],
  ["Sort", "No", "`old_only`", "One"],
);

/** What the head of each column says about the length of its texts. */
const columns = (root: ParentNode) =>
  [...root.querySelectorAll("th")].map((cell) =>
    cell.hasAttribute("data-long") ? cell.style.getPropertyValue("--chars").trim() : null,
  );

function openEditor(value: string) {
  return new Editor({
    element: document.createElement("div"),
    extensions: contentExtensions(() => ""),
    onBeforeCreate: ({ editor }) => {
      Object.assign(editor.options, { content: new ValueSync(value, editor.schema).doc });
    },
  });
}

test("a column with a long line asks for room, the same while reading and while editing", () => {
  const { container } = renderWithClient(<Markdown value={text} />);
  const editor = openEditor(text);
  expect(columns(container)).toEqual([null, "43", null, null]);
  expect(columns(editor.view.dom)).toEqual([null, "43", null, null]);
  editor.destroy();
});

test("a column asks for room as soon as a text in it gets long, and no longer without it", () => {
  const editor = openEditor(text);
  const added = "with all of its results";
  let place = 0;
  editor.state.doc.descendants((node, position) => {
    if (node.isText && node.text === "Sort") place = position + 4;
  });
  editor.commands.insertContentAt(place, ` ${added}`);
  expect(columns(editor.view.dom)).toEqual(["28", "43", null, null]);
  editor.commands.deleteRange({ from: place, to: place + added.length + 1 });
  expect(columns(editor.view.dom)).toEqual([null, "43", null, null]);
  editor.destroy();
});
